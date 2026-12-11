package auth

import (
	"sync"
	"time"
)

const (
	// 单 IP 连续 5 次失败锁 15 分钟，这是防爆破的主闸；
	// 全局配额只用来挡住“有人打满配额把主人锁在门外”，所以放宽到 1200/分钟。
	maxFailures  = 5
	lockDuration = 15 * time.Minute
	globalLimit  = 1200
	globalWindow = time.Minute
	maxIPEntries = 1000
)

type ipEntry struct {
	fails       int
	inFlight    int
	lockedUntil time.Time
	lastSeen    time.Time
}

// Limiter 是进程内的登录限流器：IP 连续失败锁定 + 全局限速。
type Limiter struct {
	mu          sync.Mutex
	ips         map[string]*ipEntry
	windowStart time.Time
	globalCount int
}

func NewLimiter() *Limiter {
	return &Limiter{ips: make(map[string]*ipEntry)}
}

// Allow 返回是否放行，以及建议的 Retry-After 秒数。
func (l *Limiter) Allow(ip string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	e := l.ips[ip]
	// 锁定中的 IP 直接拒绝：不消耗全局配额，否则一个已锁 IP 就能把所有人挡在门外。
	if e != nil && e.lockedUntil.After(now) {
		return false, retrySeconds(e.lockedUntil.Sub(now))
	}
	// 空闲超过 lockDuration 的未锁定条目，旧失败计数已不连续，清零后再判阈值。
	resetIdleFailures(e, now)
	// 失败 + 在途预约已达阈值：并发请求也不能绕过 5 次锁，且不消耗全局配额。
	if e != nil && e.fails+e.inFlight >= maxFailures {
		return false, 1
	}

	if l.windowStart.IsZero() || now.Sub(l.windowStart) >= globalWindow {
		l.windowStart = now
		l.globalCount = 0
	}
	l.globalCount++
	if l.globalCount > globalLimit {
		return false, retrySeconds(globalWindow - now.Sub(l.windowStart))
	}
	if e == nil {
		e = &ipEntry{}
		l.ips[ip] = e
	}
	e.inFlight++
	e.lastSeen = now
	return true, 0
}

// Fail 记录一次失败并结算在途预约；连续 5 次后锁定 15 分钟。
func (l *Limiter) Fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	l.evict(now, ip)

	e := l.ips[ip]
	if e == nil {
		e = &ipEntry{}
		l.ips[ip] = e
	}
	if e.inFlight > 0 {
		e.inFlight--
	}
	if e.lockedUntil.After(now) {
		e.lastSeen = now
		return
	}
	e.fails++
	if e.fails >= maxFailures {
		e.fails = 0
		e.inFlight = 0
		e.lockedUntil = now.Add(lockDuration)
	}
	e.lastSeen = now
}
