package server

import (
	"sync"
	"time"
)

const (
	// 答题上报：单个会话 120 次/分钟，全站 600 次/分钟。
	// 一个人答题的节奏远低于这个数，留足余量给 F5 之后的重放。
	quizPerSessionPerMinute = 120
	quizGlobalPerMinute     = 600
	// 会话桶超过这个数量才扫描清理，平时不花这个成本。
	quizLimiterSweepThreshold = 1024
)

type quizBucket struct {
	start time.Time
	count int
}

// quizLimiter 是固定窗口计数：先挡「一个会话刷分」，再挡「全站总量」。
// 只在答题上报这一条路径上使用，不影响其他管理接口。
type quizLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	window  time.Duration
	perSess int
	global  int
	sess    map[string]*quizBucket
	all     quizBucket
}

func newQuizLimiter() *quizLimiter {
	return &quizLimiter{
		now:     time.Now,
		window:  time.Minute,
		perSess: quizPerSessionPerMinute,
		global:  quizGlobalPerMinute,
		sess:    make(map[string]*quizBucket),
	}
}

// allow 返回是否放行；不放行时第二个值是建议的重试等待。
func (l *quizLimiter) allow(sessionID string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	retry := func(b *quizBucket) time.Duration {
		wait := b.start.Add(l.window).Sub(now)
		if wait < time.Second {
			wait = time.Second
		}
		return wait
	}

	// 全站总量先扣：它挡的是所有会话加起来打爆磁盘。
	if now.Sub(l.all.start) >= l.window {
		l.all = quizBucket{start: now}
	}
	if l.all.count >= l.global {
		return false, retry(&l.all)
	}

	b := l.sess[sessionID]
	if b == nil || now.Sub(b.start) >= l.window {
		b = &quizBucket{start: now}
		l.sess[sessionID] = b
	}
	if b.count >= l.perSess {
		return false, retry(b)
	}

	b.count++
	l.all.count++
	l.sweepLocked(now)
	return true, 0
}

func (l *quizLimiter) sweepLocked(now time.Time) {
	if len(l.sess) <= quizLimiterSweepThreshold {
		return
	}
	for id, b := range l.sess {
		if now.Sub(b.start) >= 2*l.window {
			delete(l.sess, id)
		}
	}
}
