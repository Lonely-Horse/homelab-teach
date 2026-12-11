package tests

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"homelab-teach/internal/config"
	"homelab-teach/internal/db"
	"homelab-teach/internal/server"
)

// testPassword 与 internal/server/server_test.go 的测试管理员密码一致。
// 环境搭建方式照 server_test.go（httptest + 临时 SQLite），断言全部独立重写。
const testPassword = "test-password-1234567890"

type env struct {
	t           *testing.T
	base        string
	client      *http.Client
	store       *db.Store
	ts          *httptest.Server
	fallbackKey string // httptest 监听地址的 host，即无 XFF 时 RemoteAddr 的 host
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWithDB(t, filepath.Join(t.TempDir(), "app.db"))
}

// newEnvWithDB 用指定库文件起一套服务；重启类用例用同一个 dbPath 起两次。
func newEnvWithDB(t *testing.T, dbPath string) *env {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}

	salt := []byte("0123456789abcdef0123456789abcdef")
	hash, err := pbkdf2.Key(sha256.New, testPassword, salt, 1000, 32)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("0123456789abcdef0123456789abcdef")

	cfg := &config.Config{
		Addr:         "127.0.0.1:0",
		DBPath:       dbPath,
		DevMode:      true,
		AdminSaltB64: base64.StdEncoding.EncodeToString(salt),
		AdminHashB64: base64.StdEncoding.EncodeToString(hash),
		AdminSalt:    salt,
		AdminHash:    hash,
		AdminIters:   1000,
		PwdSecret:    secret,
	}

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(t.Context()); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := server.New(cfg, store, os.DirFS("../web"), "# 测试规范\n", logger).Handler()
	ts := httptest.NewServer(handler)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Jar:     jar,
		Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	host, _, err := net.SplitHostPort(ts.Listener.Addr().String())
	if err != nil {
		t.Fatalf("解析 httptest 监听地址: %v", err)
	}

	e := &env{t: t, base: ts.URL, client: client, store: store, ts: ts, fallbackKey: host}
	t.Cleanup(func() {
		_ = store.Close()
		ts.Close()
	})
	return e
}

// close 供重启用例显式关掉第一套服务；t.Cleanup 里的重复关闭是幂等的。
func (e *env) close() {
	e.ts.Close()
	_ = e.store.Close()
}

// login 发一次登录请求；xff 为空串表示不带 X-Forwarded-For。
// 返回响应与响应体原文（失败时写进 t.Fatalf 便于复现）。
func (e *env) login(password, xff string) (*http.Response, string) {
	e.t.Helper()
	form := url.Values{"password": {password}}
	req, err := http.NewRequest(http.MethodPost, e.base+"/admin/login", strings.NewReader(form.Encode()))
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
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, string(body)
}

func (e *env) get(path string, cookie *http.Cookie) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.base+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, string(body)
}

func requireStatus(t *testing.T, label string, resp *http.Response, body string, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("%s = %d，期望 %d；body=%q", label, resp.StatusCode, want, truncate(body))
	}
}

func requireRetryAfter(t *testing.T, label string, resp *http.Response) {
	t.Helper()
	raw := resp.Header.Get("Retry-After")
	n, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("%s: Retry-After = %q，不是整数", label, raw)
	}
	if n < 1 {
		t.Fatalf("%s: Retry-After = %d，期望 >= 1", label, n)
	}
}

func truncate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
