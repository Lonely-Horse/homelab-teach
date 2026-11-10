package server

import (
	"testing"
	"time"
)

func TestMCPRateLimiterBurstRefillAndIsolation(t *testing.T) {
	clock := time.Unix(0, 0)
	l := newMCPRateLimiter()
	l.now = func() time.Time { return clock }

	for i := 0; i < mcpRateBurst; i++ {
		if ok, _ := l.allow("tok-a"); !ok {
			t.Fatalf("request %d should be allowed within burst", i+1)
		}
	}
	if ok, wait := l.allow("tok-a"); ok {
		t.Fatal("burst should be exhausted")
	} else if wait <= 0 {
		t.Fatalf("denied request should carry a positive wait, got %v", wait)
	}

	// 另一个 token 有自己的桶，不受影响。
	if ok, _ := l.allow("tok-b"); !ok {
		t.Fatal("token b should have its own bucket")
	}

	// 每秒补 1 个令牌（60/min）。
	clock = clock.Add(time.Second)
	if ok, _ := l.allow("tok-a"); !ok {
		t.Fatal("one token should refill after a second")
	}
	if ok, _ := l.allow("tok-a"); ok {
		t.Fatal("only one token should have refilled")
	}
}

func TestMCPRateLimiterDailyBytes(t *testing.T) {
	clock := time.Unix(0, 0)
	l := newMCPRateLimiter()
	l.now = func() time.Time { return clock }
	l.dailyCap = 100

	if ok, _ := l.reserveBytes("tok", 60); !ok {
		t.Fatal("60 bytes should fit")
	}
	if ok, _ := l.reserveBytes("tok", 50); ok {
		t.Fatal("110 bytes should exceed the 100 byte cap")
	}
	if ok, _ := l.reserveBytes("tok", 40); !ok {
		t.Fatal("40 more bytes should exactly fill the cap")
	}

	// 跨 UTC 日重置。
	clock = clock.Add(24 * time.Hour)
	if ok, _ := l.reserveBytes("tok", 100); !ok {
		t.Fatal("quota should reset on a new UTC day")
	}
}

func TestMCPRateLimiterChargeBytes(t *testing.T) {
	clock := time.Unix(0, 0)
	l := newMCPRateLimiter()
	l.now = func() time.Time { return clock }
	l.dailyCap = 100

	// chunked 请求读完后的补记账，也要算进每日配额。
	l.chargeBytes("tok", 60)
	if ok, _ := l.reserveBytes("tok", 50); ok {
		t.Fatal("charged bytes should count against the quota")
	}
	if ok, _ := l.reserveBytes("tok", 40); !ok {
		t.Fatal("remaining quota should still be usable")
	}
}
