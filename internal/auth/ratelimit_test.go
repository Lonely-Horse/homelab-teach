package auth

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// R1：锁定中的 IP 不得消耗全局配额。修复前 1300 次 Allow 会把 globalCount
// 顶到 1200 以上，未锁 IP 一律被全局限流挡住。
func TestLockedIPDoesNotBurnGlobalQuota(t *testing.T) {
	l := NewLimiter()
	const locked = "203.0.113.9"
	for i := 0; i < maxFailures; i++ {
		l.Fail(locked)
	}

	for i := 0; i < globalLimit+100; i++ {
		ok, retry := l.Allow(locked)
		if ok {
			t.Fatalf("Allow(locked) = true at attempt %d", i+1)
		}
		if retry < 1 {
			t.Fatalf("retry = %d at attempt %d, want >= 1", retry, i+1)
		}
	}
	if l.globalCount != 0 {
		t.Fatalf("globalCount = %d after %d locked attempts, want 0", l.globalCount, globalLimit+100)
	}
	if !l.windowStart.IsZero() {
		t.Fatalf("windowStart = %v, locked IPs must not advance the global window", l.windowStart)
	}
	if ok, retry := l.Allow("198.51.100.1"); !ok {
		t.Fatalf("fresh IP rejected with retry=%d: locked IP burned the global quota", retry)
	}
}

// R2：表超容量时不得清掉在锁条目。修复前超限会整表重建，锁一并清空。
func TestOverCapacityKeepsActiveLocks(t *testing.T) {
	l := NewLimiter()
	const locked = "203.0.113.7"
	for i := 0; i < maxFailures; i++ {
		l.Fail(locked)
	}

	// 一条空闲 10 分钟（不满 15 分钟）的旧条目：应被按 lastSeen 淘汰，但不该触发整表重建。
	const stale = "192.0.2.99"
	l.Fail(stale)
	if e := l.ips[stale]; e == nil {
		t.Fatal("stale entry missing before flood")
	} else {
		e.lastSeen = time.Now().Add(-10 * time.Minute)
	}

	for i := 0; i < maxIPEntries+100; i++ {
		l.Fail(fmt.Sprintf("198.51.100.%d", i))
	}

	e, ok := l.ips[locked]
	if !ok || !e.lockedUntil.After(time.Now()) {
		t.Fatalf("locked entry was evicted: present=%v entry=%+v", ok, e)
	}
	if _, ok := l.ips[stale]; ok {
		t.Fatal("stale unlocked entry survived capacity eviction")
	}
	if ok, retry := l.Allow(locked); ok || retry < 1 {
		t.Fatalf("Allow(locked) = (%v, %d), want (false, >=1)", ok, retry)
	}
	if n := len(l.ips); n > maxIPEntries+1 {
		t.Fatalf("len(ips) = %d, want <= %d", n, maxIPEntries+1)
	}
}

// 边界：空串当普通键处理，不 panic，也能正常锁定。
func TestAllowEmptyIPIsOrdinaryKey(t *testing.T) {
	l := NewLimiter()
	if ok, _ := l.Allow(""); !ok {
		t.Fatal("Allow(\"\") = false on a fresh limiter")
	}
	for i := 0; i < maxFailures; i++ {
		l.Fail("")
	}
	if ok, retry := l.Allow(""); ok || retry < 1 {
		t.Fatalf("Allow(\"\") after %d failures = (%v, %d), want (false, >=1)", maxFailures, ok, retry)
	}
}

// happy path：未到阈值的失败不影响放行，第 5 次失败后才锁。
func TestFailBelowThresholdDoesNotLock(t *testing.T) {
	l := NewLimiter()
	const ip = "198.51.100.5"
	for i := 0; i < maxFailures-1; i++ {
		l.Fail(ip)
	}
	if ok, _ := l.Allow(ip); !ok {
		t.Fatalf("Allow = false after %d failures, want true", maxFailures-1)
	}
	l.Fail(ip)
	if ok, retry := l.Allow(ip); ok || retry < 1 {
		t.Fatalf("Allow after %d failures = (%v, %d), want (false, >=1)", maxFailures, ok, retry)
	}
	l.Success(ip)
	if ok, _ := l.Allow(ip); !ok {
		t.Fatal("Success did not clear the entry")
	}
}

// R6：并发 Allow 先做在途预约，20 个并发最多 5 个放行；被拒的预约不烧全局配额；
// 放行者结算后该键锁定，另一个新键仍能放行。
func TestConcurrentAllowCapsGuesses(t *testing.T) {
	l := NewLimiter()
	const ip = "203.0.113.20"
	const n = 20

	start := make(chan struct{})
	release := make(chan struct{})
	var allowed int32
	var allowDone, wg sync.WaitGroup
	allowDone.Add(n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			<-start
			ok, retry := l.Allow(ip)
			if ok {
				atomic.AddInt32(&allowed, 1)
			} else if retry < 1 {
				t.Errorf("rejected Allow retry = %d, want >= 1", retry)
			}
			allowDone.Done()
			<-release
			if ok {
				l.Fail(ip)
			}
		}()
	}
	close(start)
	allowDone.Wait()

	if got := atomic.LoadInt32(&allowed); got > maxFailures {
		t.Fatalf("concurrent Allow let %d through, want <= %d", got, maxFailures)
	}
	// 20 个 Allow 全部完成、尚未结算：被拒的在途预约没有消耗全局配额。
	if got, want := l.globalCount, int(atomic.LoadInt32(&allowed)); got != want {
		t.Fatalf("globalCount = %d, want %d (rejected reservations must not burn quota)", got, want)
	}

	close(release)
	wg.Wait()

	if ok, retry := l.Allow(ip); ok || retry < 1 {
		t.Fatalf("Allow after concurrent failures = (%v, %d), want (false, >=1)", ok, retry)
	}
	if ok, _ := l.Allow("198.51.100.77"); !ok {
		t.Fatal("fresh IP rejected after concurrent failures")
	}
}

// R6：evict 必须跳过本次 Fail 的键。先 4 次失败，再用恰好 1000 个新键把表撑到 1001；
// 若当前键被淘汰，最后一次 Fail 只会重建出 fails=1，永远不会锁。
func TestEvictKeepsCurrentKey(t *testing.T) {
	l := NewLimiter()
	const ip = "203.0.113.30"
	for i := 0; i < maxFailures-1; i++ {
		l.Fail(ip)
	}

	for i := 0; i < maxIPEntries; i++ {
		l.Fail(fmt.Sprintf("198.51.100.%d", i))
	}
	if got := len(l.ips); got != maxIPEntries+1 {
		t.Fatalf("len(ips) = %d, want %d", got, maxIPEntries+1)
	}

	l.Fail(ip)
	e, ok := l.ips[ip]
	if !ok || !e.lockedUntil.After(time.Now()) {
		t.Fatalf("current key was evicted and reset: present=%v entry=%+v", ok, e)
	}
	if got := len(l.ips); got > maxIPEntries {
		t.Fatalf("len(ips) = %d after eviction, want <= %d", got, maxIPEntries)
	}
}

// R6：有在途预约（inFlight>0）的条目不能被容量淘汰，否则结算时会重建条目、丢失预约。
// 1000 个新键把表撑到 1001，第 1001 个键的 Fail 触发淘汰。
func TestEvictKeepsInFlightEntry(t *testing.T) {
	l := NewLimiter()
	const ip = "203.0.113.31"
	if ok, _ := l.Allow(ip); !ok {
		t.Fatal("Allow(inflight) = false on a fresh limiter")
	}

	for i := 0; i < maxIPEntries; i++ {
		l.Fail(fmt.Sprintf("198.51.100.%d", i))
	}
	l.Fail("198.51.100.1000") // 第 1001 个键，触发 evict

	e, ok := l.ips[ip]
	if !ok {
		t.Fatal("in-flight entry was evicted")
	}
	if e.inFlight != 1 {
		t.Fatalf("inFlight = %d, want 1", e.inFlight)
	}

	l.Success(ip)
	if _, ok := l.ips[ip]; ok {
		t.Fatal("Success did not remove the entry")
	}
}

// R7：未锁定且空闲超过 lockDuration 的条目，失败计数清零，恢复「连续失败 5 次」口径。
func TestIdleFailureWindow(t *testing.T) {
	t.Run("idle15mResets", func(t *testing.T) {
		l := NewLimiter()
		const ip = "203.0.113.40"
		for i := 0; i < maxFailures-1; i++ {
			l.Fail(ip)
		}
		l.ips[ip].lastSeen = time.Now().Add(-lockDuration - time.Minute)
		if ok, retry := l.Allow(ip); !ok {
			t.Fatalf("Allow after idle window = false (retry=%d), want true", retry)
		}
		l.Fail(ip)
		if ok, retry := l.Allow(ip); !ok {
			t.Fatalf("Allow after one fresh failure = (false, %d), want true: idle reset failed", retry)
		}
	})

	// 空闲 10 分钟不足 lockDuration，旧计数仍有效，第 5 次失败应锁。
	t.Run("shortIdleStillLocks", func(t *testing.T) {
		l := NewLimiter()
		const ip = "203.0.113.41"
		for i := 0; i < maxFailures-1; i++ {
			l.Fail(ip)
		}
		l.ips[ip].lastSeen = time.Now().Add(-10 * time.Minute)
		if ok, retry := l.Allow(ip); !ok {
			t.Fatalf("Allow after 10m idle = false (retry=%d), want true", retry)
		}
		l.Fail(ip)
		if ok, retry := l.Allow(ip); ok || retry < 1 {
			t.Fatalf("Allow after 5th failure = (%v, %d), want (false, >=1)", ok, retry)
		}
	})
}

// R6：Success 删除条目（连同在途预约），之后同键仍可放行。
func TestSuccessClearsInFlight(t *testing.T) {
	l := NewLimiter()
	const ip = "198.51.100.8"
	if ok, _ := l.Allow(ip); !ok {
		t.Fatal("Allow = false on a fresh limiter")
	}
	l.Success(ip)
	if _, ok := l.ips[ip]; ok {
		t.Fatal("Success left the entry behind")
	}
	if ok, retry := l.Allow(ip); !ok {
		t.Fatalf("Allow after Success = false (retry=%d)", retry)
	}
}
