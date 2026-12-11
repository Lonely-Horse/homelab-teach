package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// R3/Q1=甲：限流键取 X-Forwarded-For 最后一个非空段，而不是请求方可以随便塞的第一段。
func TestClientIPTakesLastForwardedFor(t *testing.T) {
	r := httptest.NewRequest("POST", "/admin/login", nil)
	r.Header.Set("X-Forwarded-For", "203.0.113.1, 198.51.100.9")
	if got := clientIP(r); got != "198.51.100.9" {
		t.Fatalf("clientIP = %q, want %q", got, "198.51.100.9")
	}
}

// 末段为空时往前找最后一个非空段，首尾空白去掉。
func TestClientIPSkipsEmptyForwardedSegments(t *testing.T) {
	cases := []string{
		"203.0.113.1,  , ",
		" 203.0.113.1 ,,",
		"203.0.113.1, \t,  ",
	}
	for _, xff := range cases {
		r := httptest.NewRequest("POST", "/admin/login", nil)
		r.Header.Set("X-Forwarded-For", xff)
		if got := clientIP(r); got != "203.0.113.1" {
			t.Fatalf("clientIP(%q) = %q, want %q", xff, got, "203.0.113.1")
		}
	}
}

// 没有该头或全空时回落到 RemoteAddr 的 host。
func TestClientIPFallsBackToRemoteAddr(t *testing.T) {
	for _, xff := range []string{"", " , ,"} {
		r := httptest.NewRequest("POST", "/admin/login", nil)
		r.RemoteAddr = "192.0.2.10:4567"
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		if got := clientIP(r); got != "192.0.2.10" {
			t.Fatalf("clientIP(xff=%q) = %q, want %q", xff, got, "192.0.2.10")
		}
	}
}

// RemoteAddr 不含端口时原样返回；段内容不校验是否合法 IP；超长头也不截断。
func TestClientIPKeepsBareRemoteAddrAndRawSegment(t *testing.T) {
	r := httptest.NewRequest("POST", "/admin/login", nil)
	r.RemoteAddr = "192.0.2.11"
	if got := clientIP(r); got != "192.0.2.11" {
		t.Fatalf("clientIP = %q, want %q", got, "192.0.2.11")
	}

	r = httptest.NewRequest("POST", "/admin/login", nil)
	r.Header.Set("X-Forwarded-For", "203.0.113.1, not-an-ip")
	if got := clientIP(r); got != "not-an-ip" {
		t.Fatalf("clientIP = %q, want %q", got, "not-an-ip")
	}

	r = httptest.NewRequest("POST", "/admin/login", nil)
	r.Header.Set("X-Forwarded-For", strings.Repeat("a", 1<<12)+", 198.51.100.8")
	if got := clientIP(r); got != "198.51.100.8" {
		t.Fatalf("clientIP with long header = %q, want %q", got, "198.51.100.8")
	}
}
