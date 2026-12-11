package tests

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// T1（R1+R4）：已锁定的攻击键真发 1300 次错密码，逐条断言 429 + Retry-After>=1；
// 随后管理员键用正确密码登录必须 303。基线（锁定也消耗全局配额）在 1300 次后
// 全局 1200/分钟已用尽，管理员会拿到 429，因此这条能区分 R1 是否落地。
func TestT1_R1R4_LockedIPFloodKeepsAdminLoginUsable(t *testing.T) {
	e := newEnv(t)
	const attacker = "203.0.113.1"
	const admin = "203.0.113.5"

	for i := 1; i <= 5; i++ {
		resp, body := e.login("wrong", attacker)
		requireStatus(t, fmt.Sprintf("T1 攻击键第 %d 次错密码", i), resp, body, http.StatusSeeOther)
	}

	for i := 1; i <= 1300; i++ {
		resp, body := e.login("wrong", attacker)
		requireStatus(t, fmt.Sprintf("T1 已锁攻击键第 %d 次（共 1300）", i), resp, body, http.StatusTooManyRequests)
		requireRetryAfter(t, fmt.Sprintf("T1 已锁攻击键第 %d 次", i), resp)
	}

	resp, body := e.login(testPassword, admin)
	requireStatus(t, "T1 1300 次洪水后管理员正确密码", resp, body, http.StatusSeeOther)
	if loc := resp.Header.Get("Location"); loc != "/admin/" {
		t.Fatalf("T1 管理员登录 Location = %q，期望 /admin/", loc)
	}
}

// T2（R2）：先锁定一个键，再用 1100 个不同 IP 各错 1 次把表撑过 1000。
// 原锁定键必须仍然 429；基线的「整表重建」会把它解锁成 303。
func TestT2_R2_OverCapacityKeepsActiveLocks(t *testing.T) {
	e := newEnv(t)
	const locked = "203.0.113.7"

	for i := 1; i <= 5; i++ {
		resp, body := e.login("wrong", locked)
		requireStatus(t, fmt.Sprintf("T2 锁定前第 %d 次", i), resp, body, http.StatusSeeOther)
	}
	resp, body := e.login("wrong", locked)
	requireStatus(t, "T2 锁定确认", resp, body, http.StatusTooManyRequests)

	for i := 0; i < 1100; i++ {
		key := fmt.Sprintf("10.0.%d.%d", i/256, i%256) // 1100 个唯一键，避开 127.0.0.1
		resp, body := e.login("wrong", key)
		requireStatus(t, fmt.Sprintf("T2 第 %d 个新键 %s", i+1, key), resp, body, http.StatusSeeOther)
	}

	resp, body = e.login("wrong", locked)
	requireStatus(t, "T2 1100 个新键之后原锁定键", resp, body, http.StatusTooManyRequests)
	requireRetryAfter(t, "T2 原锁定键", resp)
}

// T3（R3 关键判别）：XFF 取末段。先锁 198.51.100.9，再换掉首段仍用同一末段，
// 必须还是 429；基线取首段时 203.0.113.99 是新键，会放行成 303。
func TestT3_R3_KeyIsLastForwardedForSegment(t *testing.T) {
	e := newEnv(t)
	const before = "203.0.113.1, 198.51.100.9"

	for i := 1; i <= 5; i++ {
		resp, body := e.login("wrong", before)
		requireStatus(t, fmt.Sprintf("T3 锁定前第 %d 次", i), resp, body, http.StatusSeeOther)
	}

	resp, body := e.login("wrong", "203.0.113.99, 198.51.100.9")
	requireStatus(t, "T3 换掉首段、末段不变", resp, body, http.StatusTooManyRequests)
	requireRetryAfter(t, "T3 换掉首段", resp)
}

// T4（边界）：无 XFF / 全空 XFF 回落 RemoteAddr；429 带 Retry-After；
// 正确密码后 sessions 表有记录；超长 XFF 取末段；非法段原样作键（设计 ② 明确不校验）。
func TestT4_ClientIPAndLoginBoundaries(t *testing.T) {
	t.Run("无XFF回落到RemoteAddr", func(t *testing.T) {
		e := newEnv(t)
		for i := 1; i <= 5; i++ {
			resp, body := e.login("wrong", "")
			requireStatus(t, fmt.Sprintf("T4 无 XFF 第 %d 次错密码", i), resp, body, http.StatusSeeOther)
		}
		resp, body := e.login("wrong", "")
		requireStatus(t, "T4 无 XFF 第 6 次", resp, body, http.StatusTooManyRequests)
		requireRetryAfter(t, "T4 无 XFF 第 6 次", resp)

		// 显式把 XFF 设成 RemoteAddr 的 host：回落成立时应命中同一把锁。
		resp, body = e.login("wrong", e.fallbackKey)
		requireStatus(t, fmt.Sprintf("T4 XFF=%s（等于 RemoteAddr host）", e.fallbackKey), resp, body, http.StatusTooManyRequests)
	})

	t.Run("全空XFF回落到RemoteAddr", func(t *testing.T) {
		e := newEnv(t)
		for i := 1; i <= 5; i++ {
			resp, body := e.login("wrong", " , ")
			requireStatus(t, fmt.Sprintf("T4 全空 XFF 第 %d 次错密码", i), resp, body, http.StatusSeeOther)
		}
		resp, body := e.login("wrong", " , ")
		requireStatus(t, "T4 全空 XFF 第 6 次", resp, body, http.StatusTooManyRequests)
		requireRetryAfter(t, "T4 全空 XFF 第 6 次", resp)
	})

	t.Run("超长XFF取末段", func(t *testing.T) {
		e := newEnv(t)
		long := strings.Repeat("a", 8<<10)
		for i := 1; i <= 5; i++ {
			resp, body := e.login("wrong", long+", 198.51.100.88")
			requireStatus(t, fmt.Sprintf("T4 超长 XFF 第 %d 次", i), resp, body, http.StatusSeeOther)
		}
		resp, body := e.login("wrong", "198.51.100.88")
		requireStatus(t, "T4 超长 XFF 之后用末段键", resp, body, http.StatusTooManyRequests)
	})

	t.Run("非法段原样作键", func(t *testing.T) {
		e := newEnv(t)
		for i := 1; i <= 5; i++ {
			resp, body := e.login("wrong", "not-an-ip")
			requireStatus(t, fmt.Sprintf("T4 非法段第 %d 次", i), resp, body, http.StatusSeeOther)
		}
		resp, body := e.login("wrong", "not-an-ip")
		requireStatus(t, "T4 非法段第 6 次", resp, body, http.StatusTooManyRequests)
	})

	t.Run("正确密码写入sessions", func(t *testing.T) {
		e := newEnv(t)
		resp, body := e.login(testPassword, "198.51.100.77")
		requireStatus(t, "T4 正确密码", resp, body, http.StatusSeeOther)
		if loc := resp.Header.Get("Location"); loc != "/admin/" {
			t.Fatalf("T4 正确密码 Location = %q，期望 /admin/", loc)
		}
		var n int
		if err := e.store.DB.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n); err != nil {
			t.Fatalf("T4 查询 sessions: %v", err)
		}
		if n < 1 {
			t.Fatalf("T4 sessions 行数 = %d，期望 >= 1", n)
		}
	})
}

// T8（未授权访问负例）：无 cookie 访问管理 API 必须 401；登录后同一请求 200。
func TestT8_UnauthorizedAccess(t *testing.T) {
	e := newEnv(t)

	resp, body := e.get("/admin/api/tree", nil)
	requireStatus(t, "T8 未登录 GET /admin/api/tree", resp, body, http.StatusUnauthorized)

	resp, body = e.login(testPassword, "198.51.100.60")
	requireStatus(t, "T8 登录", resp, body, http.StatusSeeOther)

	resp, body = e.get("/admin/api/tree", nil)
	requireStatus(t, "T8 登录后 GET /admin/api/tree", resp, body, http.StatusOK)
}

// T9（R6 并发黑盒）：同一 XFF 键在 barrier 后同时发 20 个错密码请求。
// 断言：303 次数 <= 5、其余全 429、无 5xx；结束后同键再错一次仍 429。
// 修复前（Allow 与 Fail 是两次独立加锁）并发请求会全部先通过 Allow，
// 303 计数远超 5（基线副本对照实测 14~16/20 个 303）；修复后 Allow 做在途预约，最多 5 个放行。
func TestT9_ConcurrentFailuresLockWithoutServerError(t *testing.T) {
	e := newEnv(t)
	const key = "203.0.113.44"
	const n = 20

	type result struct {
		status int
		retry  string
		err    error
	}
	results := make([]result, n)

	reqs := make([]*http.Request, n)
	for i := range reqs {
		form := url.Values{"password": {"wrong"}}
		req, err := http.NewRequest(http.MethodPost, e.base+"/admin/login", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", key)
		reqs[i] = req
	}

	// barrier：20 个 goroutine 同时起跑，尽量让 Allow 重叠。
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			resp, err := e.client.Do(reqs[i])
			if err != nil {
				results[i].err = err
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			results[i].status = resp.StatusCode
			results[i].retry = resp.Header.Get("Retry-After")
		}(i)
	}
	close(start)
	wg.Wait()

	seeOther, tooMany := 0, 0
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("T9 并发第 %d 个请求出错: %v", i+1, r.err)
		}
		switch r.status {
		case http.StatusSeeOther:
			seeOther++
		case http.StatusTooManyRequests:
			tooMany++
			// 429 的 Retry-After 可能是锁定剩余（约 900s）或预约拒绝的 1s，都要求 >= 1。
			requireRetryAfterRaw(t, fmt.Sprintf("T9 并发第 %d 个 429", i+1), r.retry, 1)
		default:
			t.Fatalf("T9 并发第 %d 个请求 = %d，期望 303 或 429（不允许 5xx）", i+1, r.status)
		}
	}
	if seeOther > 5 {
		t.Fatalf("T9 20 个并发中有 %d 个 303，期望 <= 5（并发绕过了 5 次锁；基线对照会大量 303）", seeOther)
	}
	if seeOther+tooMany != n {
		t.Fatalf("T9 状态计数 303=%d 429=%d，合计 %d != %d", seeOther, tooMany, seeOther+tooMany, n)
	}
	t.Logf("T9 20 并发结果：303=%d 429=%d（断言 303 <= 5）", seeOther, tooMany)

	resp, body := e.login("wrong", key)
	requireStatus(t, "T9 并发结束后同键再试", resp, body, http.StatusTooManyRequests)
	// 5 次失败后进 15 分钟锁定，Retry-After 不可能是预约拒绝的 1 秒。
	requireRetryAfterRaw(t, "T9 并发结束后同键再试", resp.Header.Get("Retry-After"), 2)
}

// T11（R5 黑盒）：畸形表单必须计入单 IP 失败。
// 5 次 password=%zz → 5×400；第 6 次 → 429 且 Retry-After>=2（若只被 R6 的在途预约
// 挡住则为 1，Retry-After>=2 证明失败真的计入并触发了 15 分钟锁）；再 1300 次 → 全 429；
// 另一 XFF IP 用正确密码 → 303。修复前（ParseForm 错误不 Fail）第 6 次仍是 400。
func TestT11_MalformedFormCountsAsIPFailure(t *testing.T) {
	e := newEnv(t)
	const attacker = "203.0.113.61"
	const admin = "203.0.113.62"

	for i := 1; i <= 5; i++ {
		resp, body := e.postRaw("password=%zz", attacker)
		requireStatus(t, fmt.Sprintf("T11 畸形表单第 %d 次", i), resp, body, http.StatusBadRequest)
	}

	resp, body := e.postRaw("password=%zz", attacker)
	requireStatus(t, "T11 第 6 次畸形表单", resp, body, http.StatusTooManyRequests)
	retryRaw := resp.Header.Get("Retry-After")
	requireRetryAfterRaw(t, "T11 第 6 次畸形表单", retryRaw, 2)
	t.Logf("T11 第 6 次畸形表单：429，Retry-After=%s（>=2 证明计入 15 分钟锁）", retryRaw)

	tooMany := 0
	for i := 1; i <= 1300; i++ {
		resp, body := e.postRaw("password=%zz", attacker)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("T11 已锁畸形洪水第 %d 次 = %d，期望 429；body=%q", i, resp.StatusCode, truncate(body))
		}
		tooMany++
	}
	if tooMany != 1300 {
		t.Fatalf("T11 畸形洪水 429 计数 = %d，期望 1300", tooMany)
	}

	resp, body = e.login(testPassword, admin)
	requireStatus(t, "T11 1300 次畸形洪水后另一 IP 正确密码", resp, body, http.StatusSeeOther)
	if loc := resp.Header.Get("Location"); loc != "/admin/" {
		t.Fatalf("T11 管理员登录 Location = %q，期望 /admin/", loc)
	}
}

// postRaw 发送原始表单体（不做 url.Values 编码，便于构造非法 percent-encoding）。
func (e *env) postRaw(body, xff string) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.base+"/admin/login", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, string(b)
}

// requireRetryAfterRaw 断言原始 Retry-After 头是整数且不小于 min。
func requireRetryAfterRaw(t *testing.T, label, raw string, min int) {
	t.Helper()
	n, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("%s: Retry-After = %q，不是整数", label, raw)
	}
	if n < min {
		t.Fatalf("%s: Retry-After = %d，期望 >= %d", label, n, min)
	}
}

// T10（持-1~持-3 可自动化部分）：迁移版本/关键表；会话随 SQLite 跨重启仍在；
// 限流是进程内状态，重启清零（原锁定键重启后变 303）。
func TestT10_PersistenceAndRestartSemantics(t *testing.T) {
	dbPath := t.TempDir() + "/app.db"
	e1 := newEnvWithDB(t, dbPath)

	// 持-1：PRAGMA user_version=7，三张关键表存在。
	var version int
	if err := e1.store.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("T10 PRAGMA user_version = %d，期望 7", version)
	}
	rows, err := e1.store.DB.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name IN ('quiz_attempts','page_views','mcp_audit') ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(tables, ","); got != "mcp_audit,page_views,quiz_attempts" {
		t.Fatalf("T10 关键表 = %q，期望 mcp_audit,page_views,quiz_attempts", got)
	}

	// 登录拿 sid，并锁一个键。
	resp, body := e1.login(testPassword, "198.51.100.30")
	requireStatus(t, "T10 首次登录", resp, body, http.StatusSeeOther)
	var sid *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "sid" {
			sid = c
		}
	}
	if sid == nil {
		t.Fatal("T10 登录响应没有 sid cookie")
	}
	const lockedKey = "203.0.113.30"
	for i := 1; i <= 5; i++ {
		r, b := e1.login("wrong", lockedKey)
		requireStatus(t, fmt.Sprintf("T10 锁定前第 %d 次", i), r, b, http.StatusSeeOther)
	}
	r, b := e1.login("wrong", lockedKey)
	requireStatus(t, "T10 重启前确认锁定", r, b, http.StatusTooManyRequests)

	e1.close()
	e2 := newEnvWithDB(t, dbPath)

	// 持-2：会话在 SQLite 里，重启后仍可用。
	resp2, body2 := e2.get("/admin/api/tree", sid)
	requireStatus(t, "T10 重启后带旧会话 GET /admin/api/tree", resp2, body2, http.StatusOK)

	// 持-3：限流进程内状态，重启清零。
	resp3, body3 := e2.login("wrong", lockedKey)
	requireStatus(t, "T10 重启后原锁定键", resp3, body3, http.StatusSeeOther)
}
