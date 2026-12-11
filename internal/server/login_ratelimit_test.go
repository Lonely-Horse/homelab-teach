package server_test

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// R4：一个已被锁定的 IP 把登录接口压到 1300 次（超过全局 1200/分钟），
// 管理员本人换一个 IP 仍能用正确密码登录。走真实 Handler，不走 unit 层捷径。
func TestLockedIPFloodDoesNotLockOutOthers(t *testing.T) {
	e := newTestEnv(t)

	// 反代把真实对端追加在 X-Forwarded-For 末尾，限流键取末段（Q1=甲）。
	const attacker = "203.0.113.1, 198.51.100.9"
	const admin = "203.0.113.5, 198.51.100.77"
	const flood = 1300

	for i := 0; i < 5; i++ {
		resp := e.login("wrong", attacker)
		drain(t, resp)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("failure %d = %d, want 303", i+1, resp.StatusCode)
		}
	}
	for i := 0; i < flood; i++ {
		resp := e.login("wrong", attacker)
		drain(t, resp)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("attempt %d from locked IP = %d, want 429", i+1, resp.StatusCode)
		}
	}

	resp := e.login(testPassword, admin)
	drain(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login after flood = %d, want 303", resp.StatusCode)
	}
}

// drain 读完并立即关闭响应体，让 1300 次压测复用连接而不是各占一个 FD。
func drain(t *testing.T, resp *http.Response) {
	t.Helper()
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

// R5：畸形表单（坏 percent-encoding）必须计入同一 IP 的失败：前 5 次 400，
// 第 6 次起 429；再压 1300 次全 429；另一个 IP 用正确密码仍能登录。
func TestMalformedFormFloodDoesNotLockOutOthers(t *testing.T) {
	e := newTestEnv(t)
	const attacker = "203.0.113.41, 198.51.100.41"
	const admin = "203.0.113.42, 198.51.100.42"

	postMalformed := func() *http.Response {
		resp := e.request(http.MethodPost, "/admin/login", strings.NewReader("password=%zz"), map[string]string{
			"Content-Type":    "application/x-www-form-urlencoded",
			"X-Forwarded-For": attacker,
		})
		drain(t, resp)
		return resp
	}

	for i := 0; i < 5; i++ {
		if resp := postMalformed(); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("malformed form %d = %d, want 400", i+1, resp.StatusCode)
		}
	}
	resp := postMalformed()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("6th malformed form = %d, want 429", resp.StatusCode)
	}
	if retry, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || retry < 2 {
		// 锁定态返回剩余 15 分钟；只有「在途预约已满」的拒绝才恒为 1 秒。
		// >1 才说明畸形表单真的计入了失败（R5），而不是只被 R6 的预约挡住。
		t.Fatalf("Retry-After = %q, want integer >= 2 (locked for 15m)", resp.Header.Get("Retry-After"))
	}
	for i := 0; i < 1300; i++ {
		if resp := postMalformed(); resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("malformed flood attempt %d = %d, want 429", i+1, resp.StatusCode)
		}
	}

	resp = e.login(testPassword, admin)
	drain(t, resp)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin login after malformed flood = %d, want 303", resp.StatusCode)
	}
}
