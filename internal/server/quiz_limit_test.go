package server

import (
	"strconv"
	"testing"
	"time"
)

// 固定窗口靠可替换的 now 来测，不真的等一分钟。
func TestQuizLimiterPerSession(t *testing.T) {
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	now := base
	l := newQuizLimiter()
	l.now = func() time.Time { return now }

	for i := 1; i <= quizPerSessionPerMinute; i++ {
		ok, retry := l.allow("sess-a")
		if !ok {
			t.Fatalf("request %d rejected, want allowed", i)
		}
		if retry != 0 {
			t.Fatalf("request %d retry = %v, want 0", i, retry)
		}
	}

	ok, retry := l.allow("sess-a")
	if ok {
		t.Fatalf("request %d allowed, want rejected", quizPerSessionPerMinute+1)
	}
	if retry <= 0 || retry > l.window {
		t.Fatalf("retry = %v, want 0 < retry <= %v", retry, l.window)
	}

	// 另一个会话不受影响：限流是 per-session，不是全站共享一个桶。
	if ok, _ := l.allow("sess-b"); !ok {
		t.Fatal("other session rejected too early: per-session bucket leaked")
	}

	// 窗口滑过去之后重新放行。
	now = base.Add(l.window)
	if ok, _ := l.allow("sess-a"); !ok {
		t.Fatal("still rejected after the window elapsed")
	}
}

func TestQuizLimiterGlobalCap(t *testing.T) {
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	l := newQuizLimiter()
	l.now = func() time.Time { return base }

	// 每个会话 120 次，5 个会话正好打满 600 的全站上限。
	sessions := quizGlobalPerMinute / quizPerSessionPerMinute
	if quizGlobalPerMinute%quizPerSessionPerMinute != 0 {
		t.Fatalf("global %d 不是 per-session %d 的整数倍，测试要重算", quizGlobalPerMinute, quizPerSessionPerMinute)
	}
	for s := 0; s < sessions; s++ {
		id := string(rune('a' + s))
		for i := 0; i < quizPerSessionPerMinute; i++ {
			if ok, _ := l.allow(id); !ok {
				t.Fatalf("session %s request %d rejected, want allowed", id, i+1)
			}
		}
	}

	// 新会话此时也不能再进：全站总量已经到顶。
	if ok, retry := l.allow("fresh"); ok {
		t.Fatal("global cap not enforced")
	} else if retry <= 0 {
		t.Fatalf("global retry = %v, want > 0", retry)
	}

	// 窗口过去后恢复。
	l.now = func() time.Time { return base.Add(l.window) }
	if ok, _ := l.allow("fresh"); !ok {
		t.Fatal("global bucket not reset after the window")
	}
}

func TestQuizLimiterSweepsIdleSessions(t *testing.T) {
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	now := base
	l := newQuizLimiter()
	l.now = func() time.Time { return now }

	// 直接铺桶：走 allow 会先被全站 600 次/分钟的上限挡住，测不到清扫逻辑。
	for i := 0; i < quizLimiterSweepThreshold+10; i++ {
		l.sess["idle-"+strconv.Itoa(i)] = &quizBucket{start: base, count: 1}
	}

	// 超过清扫阈值之后，过期的会话桶应该被删掉，避免长跑时内存只增不减。
	now = base.Add(3 * l.window)
	if ok, _ := l.allow("trigger"); !ok {
		t.Fatal("unexpected rejection")
	}
	if got := len(l.sess); got > 1 {
		t.Fatalf("idle session buckets left = %d, want 1 (only the fresh one)", got)
	}
	if _, ok := l.sess["trigger"]; !ok {
		t.Fatal("fresh session bucket must survive the sweep")
	}
}
