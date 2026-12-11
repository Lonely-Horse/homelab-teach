package auth

import (
	"sort"
	"time"
)

// resetIdleFailures 在条目未锁定且空闲超过 lockDuration 时清零失败计数，
// 让「连续失败 5 次」不把中断很久的旧失败累加进新一轮。
func resetIdleFailures(e *ipEntry, now time.Time) {
	if e != nil && now.Sub(e.lastSeen) > lockDuration {
		e.fails = 0
	}
}

// retrySeconds 把剩余等待时间折成 Retry-After 秒数，最小为 1。
func retrySeconds(d time.Duration) int {
	retry := int(d.Seconds())
	if retry < 1 {
		retry = 1
	}
	return retry
}

// evict 把限流表压回 maxIPEntries 以内：先清掉锁已过期且空闲超过 lockDuration 的条目，
// 仍超限则按 lastSeen 从旧到新删。两轮都跳过 keep、锁定中、有在途预约的条目——
// 单 IP 锁是防爆破的主闸，当前键的失败计数也不能在结算前被淘汰。
func (l *Limiter) evict(now time.Time, keep string) {
	if len(l.ips) <= maxIPEntries {
		return
	}
	for k, e := range l.ips {
		if k == keep || e.lockedUntil.After(now) || e.inFlight > 0 {
			continue
		}
		if now.Sub(e.lastSeen) > lockDuration {
			delete(l.ips, k)
		}
	}
	if len(l.ips) <= maxIPEntries {
		return
	}

	unlocked := make([]string, 0, len(l.ips))
	for k, e := range l.ips {
		if k == keep || e.lockedUntil.After(now) || e.inFlight > 0 {
			continue
		}
		unlocked = append(unlocked, k)
	}
	sort.Slice(unlocked, func(i, j int) bool {
		a, b := l.ips[unlocked[i]], l.ips[unlocked[j]]
		if a.lastSeen.Equal(b.lastSeen) {
			return unlocked[i] < unlocked[j]
		}
		return a.lastSeen.Before(b.lastSeen)
	})
	for _, k := range unlocked {
		if len(l.ips) <= maxIPEntries {
			break
		}
		delete(l.ips, k)
	}
}

// Success 删除该 IP 的条目（含在途预约）。
func (l *Limiter) Success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.ips, ip)
}
