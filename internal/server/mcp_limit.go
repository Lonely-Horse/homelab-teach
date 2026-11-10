package server

import (
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	sdkAuth "github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	// 每个 token 的请求令牌桶：60 次/分钟，允许 30 次突发。
	mcpRatePerMinute = 60
	mcpRateBurst     = 30
	// 每个 token 每 UTC 日的请求体总量上限：1GiB。
	mcpDailyBytes = 1 << 30
	// 令牌桶表超过这个数量时清理陈旧条目，防止长期运行内存膨胀。
	mcpLimiterSweepThreshold = 4096
)

type mcpBucket struct {
	tokens float64
	last   time.Time
	day    string
	bytes  int64
}

// mcpRateLimiter 按 token id 记账：请求令牌桶 + 每日字节配额。
// 只在 MCP 路径上使用；人类路由有自己的登录限速。
type mcpRateLimiter struct {
	mu       sync.Mutex
	rate     float64 // tokens per second
	burst    float64
	dailyCap int64
	now      func() time.Time
	buckets  map[string]*mcpBucket
}

func newMCPRateLimiter() *mcpRateLimiter {
	return &mcpRateLimiter{
		rate:     float64(mcpRatePerMinute) / 60,
		burst:    mcpRateBurst,
		dailyCap: mcpDailyBytes,
		now:      time.Now,
		buckets:  make(map[string]*mcpBucket),
	}
}

func dayKey(t time.Time) string { return t.UTC().Format("2006-01-02") }

// bucket 返回该 token 的记账对象，顺带滚动到新的 UTC 日。
func (l *mcpRateLimiter) bucketLocked(id string, now time.Time) *mcpBucket {
	b := l.buckets[id]
	if b == nil {
		b = &mcpBucket{tokens: l.burst, last: now, day: dayKey(now)}
		l.buckets[id] = b
	}
	if today := dayKey(now); b.day != today {
		b.day = today
		b.bytes = 0
	}
	return b
}

// allow 消耗一个请求令牌。返回 false 时第二个值是可以重试的等待时长。
func (l *mcpRateLimiter) allow(id string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b := l.bucketLocked(id, now)

	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
	}
	b.last = now

	if b.tokens < 1 {
		wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
		return false, wait
	}
	b.tokens--
	l.sweepLocked(now)
	return true, 0
}

// reserveBytes 预扣一次请求的请求体字节数。n<=0 视为不占用配额。
func (l *mcpRateLimiter) reserveBytes(id string, n int64) (bool, time.Duration) {
	if n <= 0 {
		return true, 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b := l.bucketLocked(id, now)

	if b.bytes+n > l.dailyCap {
		next := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		return false, next.Sub(now)
	}
	b.bytes += n
	return true, 0
}

// chargeBytes 事后记账，用于没有 Content-Length 的 chunked 请求：
// 这一次拦不住，但下一次会被配额挡住。
func (l *mcpRateLimiter) chargeBytes(id string, n int64) {
	if n <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucketLocked(id, l.now())
	b.bytes += n
}

func (l *mcpRateLimiter) sweepLocked(now time.Time) {
	if len(l.buckets) <= mcpLimiterSweepThreshold {
		return
	}
	today := dayKey(now)
	for id, b := range l.buckets {
		if b.day != today && now.Sub(b.last) > time.Hour {
			delete(l.buckets, id)
		}
	}
}

// mcpLimit 必须在 Bearer 校验之后执行，否则拿不到 token id。
func (s *Server) mcpLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ti := sdkAuth.TokenInfoFromContext(r.Context())
		if ti == nil || ti.UserID == "" {
			next.ServeHTTP(w, r)
			return
		}

		if ok, wait := s.mcpLimiter.allow(ti.UserID); !ok {
			writeLimit(w, wait, "rate limit exceeded: too many requests for this token")
			return
		}

		// Content-Length 可见时先预扣再放行；chunked 请求没有长度，
		// 只能包一层计数器，读完再记账（这次拦不住，下次会被挡住）。
		if r.Method == http.MethodPost {
			if r.ContentLength > 0 {
				if ok, wait := s.mcpLimiter.reserveBytes(ti.UserID, r.ContentLength); !ok {
					writeLimit(w, wait, "daily upload quota exceeded for this token")
					return
				}
			} else if r.Body != nil {
				cr := &countingReadCloser{r: r.Body}
				r.Body = cr
				defer func() { s.mcpLimiter.chargeBytes(ti.UserID, cr.n) }()
			}
		}

		next.ServeHTTP(w, r)
	})
}

func writeLimit(w http.ResponseWriter, wait time.Duration, msg string) {
	secs := int(wait.Seconds()) + 1
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	http.Error(w, msg, http.StatusTooManyRequests)
}

type countingReadCloser struct {
	r io.ReadCloser
	n int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (c *countingReadCloser) Close() error { return c.r.Close() }
