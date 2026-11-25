package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	teachAuth "homelab-teach/internal/auth"
	"homelab-teach/internal/db"
)

func (e *testEnv) createMCPToken(name, scopes string, rootID int64, expires time.Time) string {
	e.t.Helper()
	tok, err := teachAuth.NewMCPToken()
	if err != nil {
		e.t.Fatal(err)
	}
	err = e.store.CreateMCPToken(e.t.Context(), e.store.DB, &db.MCPToken{
		ID:           tok.ID,
		Name:         name,
		TokenHash:    tok.Hash,
		Prefix:       tok.Prefix,
		Scopes:       scopes,
		RootFolderID: rootID,
		CreatedAt:    time.Now().Unix(),
		ExpiresAt:    expires.Unix(),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		_ = e.store.RevokeMCPToken(context.Background(), e.store.DB, tok.ID, time.Now().Unix())
	})
	return tok.Plain
}

func (e *testEnv) mcpRoot(name string) *db.Folder {
	e.t.Helper()
	f, err := e.store.FindOrCreatePrivateFolder(e.t.Context(), 1, name)
	if err != nil {
		e.t.Fatal(err)
	}
	return f
}

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	// 模拟反代：工具返回的绝对链接由这些头推出来（不再写死域名）。
	req.Header.Set("X-Forwarded-Host", "app.test")
	req.Header.Set("X-Forwarded-Proto", "http")
	return b.base.RoundTrip(req)
}

func (e *testEnv) connectMCP(token string) *mcp.ClientSession {
	e.t.Helper()
	transport := &mcp.StreamableClientTransport{
		Endpoint:             e.base + "/mcp",
		HTTPClient:           &http.Client{Transport: bearerTransport{token: token, base: http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "homelab-teach-test", Version: "1.0.0"}, nil)
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		e.t.Fatalf("connect mcp: %v", err)
	}
	e.t.Cleanup(func() { _ = session.Close() })
	return session
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return res
}

func decodeStructured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool returned error: %s", toolText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode structured result: %v (%s)", err, raw)
	}
	return out
}

func toolText(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestMCPInitializeAndListTools(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("rikkahub", "folders:read folders:create lessons:read lessons:write", root.ID, time.Now().Add(time.Hour))

	session := e.connectMCP(token)

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool, len(tools.Tools))
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	want := []string{
		"list_folders", "ensure_folder", "upload_lesson", "upload_lessons", "list_lessons",
		"search_lessons", "delete_lesson", "rename_lesson", "move_lesson", "set_folder_visibility",
		"get_lesson", "list_quiz_mistakes",
		"get_course_meta", "set_course_meta", "append_learning_record", "list_learning_records",
		"get_lesson_guide", "list_lesson_revisions", "restore_lesson_revision",
	}
	for _, name := range want {
		if !names[name] {
			t.Fatalf("tool %q not exposed; got %v", name, names)
		}
	}
	if len(names) != len(want) {
		t.Fatalf("tool count = %d, want %d (%v)", len(names), len(want), names)
	}
}

func TestMCPUploadAndList(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("cli", "folders:read folders:create lessons:read lessons:write", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	res := callTool(t, session, "ensure_folder", map[string]any{"path": "数据结构/第3章"})
	created := decodeStructured[struct {
		ID      int64    `json:"id"`
		Path    string   `json:"path"`
		Created []string `json:"created"`
	}](t, res)
	if len(created.Created) != 2 || created.Path != "数据结构/第3章" {
		t.Fatalf("ensure_folder = %+v", created)
	}

	html := `<!doctype html><html><head><title>链表</title></head><body><h1>链表</h1></body></html>`
	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "数据结构/第3章",
		"filename":    "01-linked-list.html",
		"html":        html,
		"lesson":      1,
	})
	up := decodeStructured[struct {
		Status          string `json:"status"`
		PageID          string `json:"page_id"`
		FolderID        int64  `json:"folder_id"`
		Title           string `json:"title"`
		EffectivePublic bool   `json:"effective_public"`
		URL             string `json:"url"`
	}](t, res)
	if up.Status != "created" || up.EffectivePublic || up.Title != "链表" {
		t.Fatalf("upload = %+v", up)
	}
	if !strings.HasPrefix(up.URL, "http://app.test/") {
		t.Fatalf("url = %q", up.URL)
	}

	// 相同内容重复上传应被跳过，不产生新页面。
	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "数据结构/第3章",
		"filename":    "01-linked-list.html",
		"html":        html,
	})
	again := decodeStructured[struct {
		Status string `json:"status"`
		PageID string `json:"page_id"`
	}](t, res)
	if again.Status != "skipped" || again.PageID != up.PageID {
		t.Fatalf("second upload = %+v", again)
	}

	pages, err := e.store.PagesByFolder(t.Context(), e.store.DB, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || pages[0].Filename != "01-linked-list.html" {
		t.Fatalf("stored pages = %+v", pages)
	}

	res = callTool(t, session, "list_lessons", map[string]any{"folder_path": "数据结构/第3章"})
	listed := decodeStructured[struct {
		FolderID int64 `json:"folder_id"`
		Lessons  []struct {
			Filename string `json:"filename"`
			Sort     int64  `json:"sort"`
		} `json:"lessons"`
	}](t, res)
	if listed.FolderID != created.ID || len(listed.Lessons) != 1 || listed.Lessons[0].Sort != 1000 {
		t.Fatalf("list_lessons = %+v", listed)
	}

	res = callTool(t, session, "list_folders", map[string]any{})
	folders := decodeStructured[struct {
		RootFolderID int64 `json:"root_folder_id"`
		Folders      []struct {
			Path            string `json:"path"`
			EffectivePublic bool   `json:"effective_public"`
		} `json:"folders"`
	}](t, res)
	if folders.RootFolderID != root.ID || len(folders.Folders) != 2 || folders.Folders[1].Path != "数据结构/第3章" {
		t.Fatalf("list_folders = %+v", folders)
	}
	if folders.Folders[1].EffectivePublic {
		t.Fatal("AI 上传的目录不应默认公开")
	}
}

func TestMCPPathTraversalRejected(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("cli", "folders:create lessons:write", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	for _, p := range []string{"../etc", "a/../../b", `a\b`} {
		res := callTool(t, session, "ensure_folder", map[string]any{"path": p})
		if !res.IsError {
			t.Fatalf("path %q should be rejected, got %s", p, toolText(res))
		}
	}

	res := callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "",
		"filename":    "../evil.html",
		"html":        "<html></html>",
	})
	if !res.IsError {
		t.Fatalf("filename traversal should be rejected, got %s", toolText(res))
	}
}

func TestMCPRequiresScopeAndBearer(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	readOnly := e.createMCPToken("readonly", "folders:read lessons:read", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(readOnly)

	res := callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "",
		"filename":    "a.html",
		"html":        "<html><head><title>a</title></head><body>a</body></html>",
	})
	if !res.IsError || !strings.Contains(toolText(res), "lessons:write") {
		t.Fatalf("expected scope error, got %q", toolText(res))
	}

	// 管理员 cookie 不能当 MCP 凭证用。
	resp := e.login(testPassword, "198.51.100.9")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login = %d", resp.StatusCode)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`
	req := e.request(http.MethodPost, "/mcp", strings.NewReader(body), map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json, text/event-stream",
	})
	if req.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cookie-only /mcp = %d, want 401", req.StatusCode)
	}

	// 撤销后的 token 立即失效。
	tok := e.createMCPToken("temp", "folders:read", root.ID, time.Now().Add(time.Hour))
	hash := teachAuth.HashMCPToken(tok)
	row, err := e.store.MCPTokenByHash(t.Context(), e.store.DB, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.RevokeMCPToken(t.Context(), e.store.DB, row.ID, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	req = e.request(http.MethodPost, "/mcp", strings.NewReader(body), map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json, text/event-stream",
		"Authorization": "Bearer " + tok,
	})
	if req.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token = %d, want 401", req.StatusCode)
	}
}

func TestMCPLegacySSETransport(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("legacy", "folders:read lessons:read", root.ID, time.Now().Add(time.Hour))

	transport := &mcp.SSEClientTransport{
		Endpoint:   e.base + "/sse",
		HTTPClient: &http.Client{Transport: bearerTransport{token: token, base: http.DefaultTransport}},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "legacy-test", Version: "1.0.0"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect legacy sse: %v", err)
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 19 {
		t.Fatalf("tools = %d, want 19", len(tools.Tools))
	}
}

func TestMCPUploadCreatesOnlyWithScope(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")

	// 目录已手动建好时，只需要 lessons:write。
	if _, err := e.store.FindOrCreatePrivateFolder(t.Context(), root.ID, "已存在"); err != nil {
		t.Fatal(err)
	}
	writer := e.createMCPToken("writer", "lessons:write", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(writer)

	res := callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "已存在",
		"filename":    "a.html",
		"html":        "<html><head><title>a</title></head><body>a</body></html>",
	})
	out := decodeStructured[struct {
		Status         string   `json:"status"`
		CreatedFolders []string `json:"created_folders"`
	}](t, res)
	if out.Status != "created" || len(out.CreatedFolders) != 0 {
		t.Fatalf("upload into existing folder = %+v", out)
	}

	// 目录不存在时，没有 folders:create 就必须失败，且不能留下空目录。
	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "新目录/子目录",
		"filename":    "b.html",
		"html":        "<html><head><title>b</title></head><body>b</body></html>",
	})
	if !res.IsError || !strings.Contains(toolText(res), "does not exist") {
		t.Fatalf("expected missing-folder error, got %q", toolText(res))
	}
	var n int
	if err := e.store.DB.QueryRow(
		`SELECT count(*) FROM folders WHERE parent_id = ? AND name = '新目录'`, root.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("失败的上传不应留下目录，found %d", n)
	}
}

func TestMCPUploadLessonsAtomic(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("batch", "folders:read folders:create lessons:read lessons:write", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	page := func(title string) string {
		return "<!doctype html><html><head><title>" + title + "</title></head><body><h1>" + title + "</h1></body></html>"
	}

	// 成功：一次调用写 3 个文件，目录也在同一事务里建出来。
	res := callTool(t, session, "upload_lessons", map[string]any{
		"folder_path": "Go/第1章",
		"files": []map[string]any{
			{"filename": "01-a.html", "html": page("A"), "lesson": 1},
			{"filename": "02-b.html", "html": page("B"), "lesson": 2},
			{"filename": "03-c.html", "html": page("C"), "lesson": 3},
		},
	})
	out := decodeStructured[struct {
		Status         string   `json:"status"`
		FolderID       int64    `json:"folder_id"`
		CreatedFolders []string `json:"created_folders"`
		Files          []struct {
			Filename string `json:"filename"`
			Status   string `json:"status"`
			Sort     int64  `json:"sort"`
		} `json:"files"`
	}](t, res)
	if out.Status != "committed" || len(out.Files) != 3 || len(out.CreatedFolders) != 2 {
		t.Fatalf("batch = %+v", out)
	}
	if out.Files[2].Sort != 3000 || out.Files[2].Status != "created" {
		t.Fatalf("third file = %+v", out.Files[2])
	}
	pages, err := e.store.PagesByFolder(t.Context(), e.store.DB, out.FolderID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 {
		t.Fatalf("pages = %d, want 3", len(pages))
	}

	var before int
	if err := e.store.DB.QueryRow(`SELECT count(*) FROM pages`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	// 失败：第 2 篇不是合法 HTML，整批回滚，目录也不能留下。
	res = callTool(t, session, "upload_lessons", map[string]any{
		"folder_path": "回滚/不该存在",
		"files": []map[string]any{
			{"filename": "01-ok.html", "html": page("OK")},
			{"filename": "02-bad.html", "html": "not html at all"},
		},
	})
	if !res.IsError {
		t.Fatalf("batch with invalid HTML should fail, got %s", toolText(res))
	}
	var after int
	if err := e.store.DB.QueryRow(`SELECT count(*) FROM pages`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("回滚失败：pages %d -> %d", before, after)
	}
	var n int
	if err := e.store.DB.QueryRow(
		`SELECT count(*) FROM folders WHERE name IN ('回滚', '不该存在')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("回滚失败：留下了 %d 个目录", n)
	}

	// 批内重名：直接拒绝，避免后一个静默覆盖前一个。
	res = callTool(t, session, "upload_lessons", map[string]any{
		"folder_path": "Go/第1章",
		"files": []map[string]any{
			{"filename": "same.html", "html": page("X")},
			{"filename": "same.html", "html": page("Y")},
		},
	})
	if !res.IsError || !strings.Contains(toolText(res), "duplicate filename") {
		t.Fatalf("duplicate filename should fail, got %q", toolText(res))
	}

	// 已有目录 + 无 folders:create：允许写入。
	writer := e.createMCPToken("writer", "lessons:write", root.ID, time.Now().Add(time.Hour))
	ws := e.connectMCP(writer)
	res = callTool(t, ws, "upload_lessons", map[string]any{
		"folder_path": "Go/第1章",
		"files": []map[string]any{
			{"filename": "04-d.html", "html": page("D")},
		},
	})
	okOut := decodeStructured[struct {
		Status string `json:"status"`
	}](t, res)
	if okOut.Status != "committed" {
		t.Fatalf("existing folder with lessons:write = %+v", okOut)
	}
}

// 用 SQLite trigger 在事务中途制造引擎级失败，验证「写了一半」会整体回滚。
// 前面的校验失败发生在开事务之前，测不到这一层。
func TestMCPUploadLessonsRollsBackOnDBError(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("fault", "folders:create lessons:write", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	if _, err := e.store.DB.Exec(
		`CREATE TRIGGER fail_insert BEFORE INSERT ON pages
		 WHEN NEW.filename = 'zz-fail.html'
		 BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
		t.Fatal(err)
	}

	var before int
	if err := e.store.DB.QueryRow(`SELECT count(*) FROM pages`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	page := func(title string) string {
		return "<!doctype html><html><head><title>" + title + "</title></head><body>" + title + "</body></html>"
	}
	res := callTool(t, session, "upload_lessons", map[string]any{
		"folder_path": "事务/回滚",
		"files": []map[string]any{
			{"filename": "01-ok.html", "html": page("A")},
			{"filename": "zz-fail.html", "html": page("B")},
			{"filename": "02-ok.html", "html": page("C")},
		},
	})
	if !res.IsError {
		t.Fatalf("expected injected failure, got %s", toolText(res))
	}

	var after int
	if err := e.store.DB.QueryRow(`SELECT count(*) FROM pages`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("事务未回滚：pages %d -> %d", before, after)
	}
	var n int
	if err := e.store.DB.QueryRow(
		`SELECT count(*) FROM folders WHERE name IN ('事务', '回滚')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("事务未回滚：目录留下了 %d 个", n)
	}
}

// 必须与 mcp_limit.go 的 mcpRateBurst 一致。
const mcpTestBurst = 30

func TestMCPRateLimitPerToken(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("rl", "folders:read", root.ID, time.Now().Add(time.Hour))

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	got429 := 0
	retryAfter := ""
	for i := 0; i < mcpTestBurst+5; i++ {
		resp := e.request(http.MethodPost, "/mcp", strings.NewReader(body), map[string]string{
			"Content-Type":  "application/json",
			"Accept":        "application/json, text/event-stream",
			"Authorization": "Bearer " + token,
		})
		if resp.StatusCode == http.StatusTooManyRequests {
			got429++
			retryAfter = resp.Header.Get("Retry-After")
		}
	}
	if got429 == 0 {
		t.Fatalf("after %d requests expected at least one 429", mcpTestBurst+5)
	}
	if retryAfter == "" {
		t.Fatal("429 must carry Retry-After")
	}
}

func TestMCPOverwritePolicy(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	folder, err := e.store.FindOrCreatePrivateFolder(t.Context(), root.ID, "人建")
	if err != nil {
		t.Fatal(err)
	}

	if resp := e.login(testPassword, "198.51.100.3"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login = %d", resp.StatusCode)
	}
	adminUpload := func(name, html string) *http.Response {
		body, ct := multipartBodyField(t, "file",
			map[string]string{"folder_id": strconv.FormatInt(folder.ID, 10)},
			[]filePart{{name, html}})
		return e.request(http.MethodPost, "/admin/api/pages", body, map[string]string{"Content-Type": ct})
	}

	adminHTML := `<!doctype html><html><head><title>人写</title></head><body><p>human</p></body></html>`
	if resp := adminUpload("shared.html", adminHTML); resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin upload = %d", resp.StatusCode)
	}

	token := e.createMCPToken("ai", "folders:read lessons:read lessons:write", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	aiHTML := `<!doctype html><html><head><title>AI</title></head><body>ai</body></html>`
	res := callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "人建",
		"filename":    "shared.html",
		"html":        aiHTML,
	})
	if !res.IsError || !strings.Contains(toolText(res), "refusing to overwrite") {
		t.Fatalf("AI must not overwrite an admin page, got %q", toolText(res))
	}
	pc, err := e.store.PageContent(t.Context(), e.store.DB, folder.ID, "shared.html")
	if err != nil {
		t.Fatal(err)
	}
	if string(pc.HTML) != adminHTML || pc.Source != db.SourceAdmin {
		t.Fatalf("admin page changed: source=%s", pc.Source)
	}

	// AI 写自己的文件并覆盖自己。
	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "人建",
		"filename":    "ai.html",
		"html":        aiHTML,
	})
	if out := decodeStructured[struct {
		Status string `json:"status"`
	}](t, res); out.Status != "created" {
		t.Fatalf("first AI upload = %+v", out)
	}
	aiHTML2 := `<!doctype html><html><head><title>AI2</title></head><body>ai2</body></html>`
	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "人建",
		"filename":    "ai.html",
		"html":        aiHTML2,
	})
	if out := decodeStructured[struct {
		Status string `json:"status"`
	}](t, res); out.Status != "updated" {
		t.Fatalf("AI overwriting its own page = %+v", out)
	}
	pai, err := e.store.PageByFolderFilename(t.Context(), e.store.DB, folder.ID, "ai.html")
	if err != nil {
		t.Fatal(err)
	}
	if pai.Source != db.SourceMCP || pai.SHA256 == "" {
		t.Fatalf("AI page source = %q", pai.Source)
	}

	// admin 覆盖 AI 页面后，归属变成 admin，AI 不能再改。
	if resp := adminUpload("ai.html", adminHTML); resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin overwrite = %d", resp.StatusCode)
	}
	pai, err = e.store.PageByFolderFilename(t.Context(), e.store.DB, folder.ID, "ai.html")
	if err != nil {
		t.Fatal(err)
	}
	if pai.Source != db.SourceAdmin {
		t.Fatalf("after admin overwrite source = %q, want admin", pai.Source)
	}

	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "人建",
		"filename":    "ai.html",
		"html":        `<!doctype html><html><head><title>AI3</title></head><body>ai3</body></html>`,
	})
	if !res.IsError {
		t.Fatalf("AI must lose ownership after an admin edit, got %q", toolText(res))
	}
}

func TestMCPTokenNotFoundFolder(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("cli", "folders:read lessons:read", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	res := callTool(t, session, "list_lessons", map[string]any{"folder_path": "不存在"})
	if !res.IsError || !strings.Contains(toolText(res), "folder not found") {
		t.Fatalf("expected folder not found, got %q", toolText(res))
	}
}

// insertAdminPage 直接往库里写一篇 source=admin 的课件，
// 模拟“人通过管理端上传、MCP 不能改”的历史内容。
func (e *testEnv) insertAdminPage(folderID int64, filename, title, body string) string {
	e.t.Helper()
	raw := []byte(`<!doctype html><html><head><title>` + title + `</title></head><body>` + body + `</body></html>`)
	sum := sha256.Sum256(raw)
	id := "admin-" + filename
	now := time.Now().Unix()
	err := e.store.InsertPage(e.t.Context(), e.store.DB, &db.Page{
		PageMeta: db.PageMeta{
			ID:        id,
			FolderID:  folderID,
			Filename:  filename,
			Title:     title,
			Size:      int64(len(raw)),
			SHA256:    hex.EncodeToString(sum[:]),
			Source:    db.SourceAdmin,
			CreatedAt: now,
			UpdatedAt: now,
		},
		HTML:     raw,
		BodyText: body,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestMCPManageLessonsAcrossTokens(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")

	// token A 上传，token B 管理：权限只看 scope 和 root，不看上传者。
	writer := e.createMCPToken("writer", "folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage", root.ID, time.Now().Add(time.Hour))
	managerToken := e.createMCPToken("manager", "folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage", root.ID, time.Now().Add(time.Hour))

	w := e.connectMCP(writer)
	res := callTool(t, w, "upload_lesson", map[string]any{
		"folder_path": "课程",
		"filename":    "a.html",
		"html":        `<!doctype html><html><head><title>链表</title></head><body>链表 节点</body></html>`,
	})
	if res.IsError {
		t.Fatalf("upload: %s", toolText(res))
	}

	m := e.connectMCP(managerToken)

	// 改名：a.html -> b.html
	res = callTool(t, m, "rename_lesson", map[string]any{
		"folder_path":  "课程",
		"filename":     "a.html",
		"new_filename": "b.html",
	})
	renamed := decodeStructured[struct {
		Status      string `json:"status"`
		OldFilename string `json:"old_filename"`
		Filename    string `json:"filename"`
	}](t, res)
	if renamed.Status != "renamed" || renamed.OldFilename != "a.html" || renamed.Filename != "b.html" {
		t.Fatalf("rename = %+v", renamed)
	}

	// 同名冲突：再上传 a.html 后改名到 b.html 必须失败。
	res = callTool(t, w, "upload_lesson", map[string]any{
		"folder_path": "课程",
		"filename":    "a.html",
		"html":        `<!doctype html><html><head><title>数组</title></head><body>数组</body></html>`,
	})
	if res.IsError {
		t.Fatalf("second upload: %s", toolText(res))
	}
	res = callTool(t, m, "rename_lesson", map[string]any{
		"folder_path":  "课程",
		"filename":     "a.html",
		"new_filename": "b.html",
	})
	if !res.IsError || !strings.Contains(toolText(res), "already contains") {
		t.Fatalf("expected rename conflict, got %q", toolText(res))
	}

	// 移动：课程/b.html -> 归档/2026/b.html（自动建目录）
	res = callTool(t, m, "move_lesson", map[string]any{
		"folder_path":    "课程",
		"filename":       "b.html",
		"to_folder_path": "归档/2026",
	})
	moved := decodeStructured[struct {
		Status          string   `json:"status"`
		FromFolderPath  string   `json:"from_folder_path"`
		ToFolderPath    string   `json:"to_folder_path"`
		CreatedFolders  []string `json:"created_folders"`
		EffectivePublic bool     `json:"effective_public"`
	}](t, res)
	if moved.Status != "moved" || moved.ToFolderPath != "归档/2026" || len(moved.CreatedFolders) != 2 {
		t.Fatalf("move = %+v", moved)
	}
	if moved.EffectivePublic {
		t.Fatal("MCP 目录默认应为私有")
	}

	// 搜索：能找到，source=mcp。
	res = callTool(t, m, "search_lessons", map[string]any{"query": "链表"})
	found := decodeStructured[struct {
		Count   int `json:"count"`
		Lessons []struct {
			Filename   string `json:"filename"`
			FolderPath string `json:"folder_path"`
			Source     string `json:"source"`
		} `json:"lessons"`
	}](t, res)
	if found.Count != 1 || found.Lessons[0].FolderPath != "归档/2026" || found.Lessons[0].Source != db.SourceMCP {
		t.Fatalf("search = %+v", found)
	}

	// 删除。
	res = callTool(t, m, "delete_lesson", map[string]any{
		"folder_path": "归档/2026",
		"filename":    "b.html",
	})
	del := decodeStructured[struct {
		Status string `json:"status"`
	}](t, res)
	if del.Status != "deleted" {
		t.Fatalf("delete = %+v", del)
	}
	if _, err := e.store.PageByFolderFilename(t.Context(), e.store.DB, movedFolderID(t, e, "AI-Inbox/归档/2026"), "b.html"); err == nil {
		t.Fatal("page should be gone after delete")
	}
}

// movedFolderID 按路径找目录，找不到就 t.Fatal。
func movedFolderID(t *testing.T, e *testEnv, path string) int64 {
	t.Helper()
	folders, err := e.store.Folders(t.Context(), e.store.DB)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[int64]db.Folder, len(folders))
	children := make(map[int64][]db.Folder)
	for _, f := range folders {
		byID[f.ID] = f
		children[f.ParentID] = append(children[f.ParentID], f)
	}
	cur := int64(1)
	for _, seg := range strings.Split(path, "/") {
		next := int64(0)
		for _, f := range children[cur] {
			if f.Name == seg {
				next = f.ID
				break
			}
		}
		if next == 0 {
			t.Fatalf("folder %q not found", path)
		}
		cur = next
	}
	return cur
}

func TestMCPAdminLessonsAreReadOnly(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("manager", "folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	// 人在 root 里放了一篇课件。
	adminID := e.insertAdminPage(root.ID, "human.html", "网络基础", "TCP 三次握手")

	// 能搜到，而且能看出是人上传的。
	res := callTool(t, session, "search_lessons", map[string]any{"query": "三次握手"})
	found := decodeStructured[struct {
		Count   int `json:"count"`
		Lessons []struct {
			PageID   string `json:"page_id"`
			Filename string `json:"filename"`
			Source   string `json:"source"`
		} `json:"lessons"`
	}](t, res)
	if found.Count != 1 || found.Lessons[0].PageID != adminID || found.Lessons[0].Source != db.SourceAdmin {
		t.Fatalf("search admin lesson = %+v", found)
	}

	// 能列出来。
	res = callTool(t, session, "list_lessons", map[string]any{"folder_path": ""})
	listed := decodeStructured[struct {
		Lessons []struct {
			Filename string `json:"filename"`
			Source   string `json:"source"`
		} `json:"lessons"`
	}](t, res)
	if len(listed.Lessons) != 1 || listed.Lessons[0].Source != db.SourceAdmin {
		t.Fatalf("list_lessons = %+v", listed)
	}

	// 但不能删、不能改名、不能移动、不能覆盖。
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"delete_lesson", map[string]any{"folder_path": "", "filename": "human.html"}},
		{"rename_lesson", map[string]any{"folder_path": "", "filename": "human.html", "new_filename": "x.html"}},
		{"move_lesson", map[string]any{"folder_path": "", "filename": "human.html", "to_folder_path": "归档"}},
	} {
		res := callTool(t, session, tc.tool, tc.args)
		if !res.IsError || !strings.Contains(toolText(res), "source=mcp") {
			t.Fatalf("%s on admin lesson: %q", tc.tool, toolText(res))
		}
	}

	// 上传同名文件同样被拒（覆盖保护），错误里点名 admin。
	res = callTool(t, session, "upload_lesson", map[string]any{
		"folder_path": "",
		"filename":    "human.html",
		"html":        `<!doctype html><html><head><title>x</title></head><body>x</body></html>`,
	})
	if !res.IsError || !strings.Contains(toolText(res), "uploaded by admin") {
		t.Fatalf("upload over admin lesson: %q", toolText(res))
	}

	// 课件还在，内容没被改。
	p, err := e.store.PageByID(t.Context(), e.store.DB, adminID)
	if err != nil || p.Source != db.SourceAdmin || p.Title != "网络基础" {
		t.Fatalf("admin page mutated: %+v %v", p, err)
	}
}

func TestMCPFolderVisibility(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("manager", "folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	// MCP 自己建的目录可以公开。
	callTool(t, session, "ensure_folder", map[string]any{"path": "公开目录"})
	res := callTool(t, session, "set_folder_visibility", map[string]any{"folder_path": "公开目录", "visibility": "public"})
	pub := decodeStructured[struct {
		Status          string `json:"status"`
		IsPublic        *int   `json:"is_public"`
		EffectivePublic bool   `json:"effective_public"`
	}](t, res)
	if pub.Status != "updated" || pub.IsPublic == nil || *pub.IsPublic != 1 || !pub.EffectivePublic {
		t.Fatalf("set public = %+v", pub)
	}

	// 改回 inherit。
	res = callTool(t, session, "set_folder_visibility", map[string]any{"folder_path": "公开目录", "visibility": "inherit"})
	inh := decodeStructured[struct {
		Status   string `json:"status"`
		IsPublic *int   `json:"is_public"`
	}](t, res)
	if inh.IsPublic != nil || inh.Status != "updated" {
		t.Fatalf("set inherit = %+v", inh)
	}

	// 里面放了 admin 课件后就不许再公开。
	callTool(t, session, "ensure_folder", map[string]any{"path": "混合目录"})
	mixed := movedFolderID(t, e, "AI-Inbox/混合目录")
	e.insertAdminPage(mixed, "human.html", "人工", "人工正文")
	res = callTool(t, session, "set_folder_visibility", map[string]any{"folder_path": "混合目录", "visibility": "public"})
	if !res.IsError || !strings.Contains(toolText(res), "admin lesson") {
		t.Fatalf("expected admin-lesson refusal, got %q", toolText(res))
	}

	// 站点根是 admin 建的，不许改。
	rootToken := e.createMCPToken("root", "folders:read,folders:write", 1, time.Now().Add(time.Hour))
	res = callTool(t, e.connectMCP(rootToken), "set_folder_visibility", map[string]any{"folder_path": "", "visibility": "public"})
	if !res.IsError || !strings.Contains(toolText(res), "created by admin") {
		t.Fatalf("expected root refusal, got %q", toolText(res))
	}

	// 非法取值。
	res = callTool(t, session, "set_folder_visibility", map[string]any{"folder_path": "公开目录", "visibility": "secret"})
	if !res.IsError {
		t.Fatalf("expected invalid visibility error, got %q", toolText(res))
	}
}

func TestMCPManageRequiresScope(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("AI-Inbox")
	token := e.createMCPToken("reader", "folders:read,lessons:read", root.ID, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	// 先放一篇 mcp 课件，确保失败原因是 scope 而不是目标不存在。
	if _, err := e.store.FindOrCreatePrivateFolder(t.Context(), root.ID, "课程"); err != nil {
		t.Fatal(err)
	}
	writer := e.createMCPToken("writer", "lessons:write", root.ID, time.Now().Add(time.Hour))
	callTool(t, e.connectMCP(writer), "upload_lesson", map[string]any{
		"folder_path": "课程",
		"filename":    "a.html",
		"html":        `<!doctype html><html><head><title>a</title></head><body>a</body></html>`,
	})

	for _, tc := range []struct {
		tool  string
		scope string
		args  map[string]any
	}{
		{"delete_lesson", "lessons:manage", map[string]any{"folder_path": "课程", "filename": "a.html"}},
		{"rename_lesson", "lessons:manage", map[string]any{"folder_path": "课程", "filename": "a.html", "new_filename": "b.html"}},
		{"move_lesson", "lessons:manage", map[string]any{"folder_path": "课程", "filename": "a.html", "to_folder_path": "归档"}},
		{"set_folder_visibility", "folders:write", map[string]any{"folder_path": "课程", "visibility": "public"}},
	} {
		res := callTool(t, session, tc.tool, tc.args)
		if !res.IsError || !strings.Contains(toolText(res), tc.scope) {
			t.Fatalf("%s without scope: %q", tc.tool, toolText(res))
		}
	}
}

func TestMCPSearchOnlyTokenSubtree(t *testing.T) {
	e := newTestEnv(t)
	rootA := e.mcpRoot("AI-Inbox")
	rootB := e.mcpRoot("Other-Root")
	tokenA := e.createMCPToken("a", "folders:read,lessons:read", rootA.ID, time.Now().Add(time.Hour))

	e.insertAdminPage(rootB.ID, "secret.html", "别人的课件", "不该看见的关键字")

	res := callTool(t, e.connectMCP(tokenA), "search_lessons", map[string]any{"query": "不该看见"})
	out := decodeStructured[struct {
		Count int `json:"count"`
	}](t, res)
	if out.Count != 0 {
		t.Fatalf("search leaked across roots: %+v", out)
	}
}

// 站点根 id=1 的 parent_id 也是 1；以 / 为根的 token 不能因此递归爆栈。
func TestMCPRootTokenListsWholeSite(t *testing.T) {
	e := newTestEnv(t)
	token := e.createMCPToken("root", "folders:read,lessons:read", 1, time.Now().Add(time.Hour))
	session := e.connectMCP(token)

	e.insertAdminPage(1, "homework.html", "全站课件", "站点根正文")
	if _, err := e.store.FindOrCreatePrivateFolder(t.Context(), 1, "AI-Inbox"); err != nil {
		t.Fatal(err)
	}

	res := callTool(t, session, "list_folders", map[string]any{})
	folders := decodeStructured[struct {
		RootFolderID int64 `json:"root_folder_id"`
		Folders      []struct {
			Path   string `json:"path"`
			Folder int64  `json:"id"`
		} `json:"folders"`
	}](t, res)
	if folders.RootFolderID != 1 {
		t.Fatalf("root = %d, want 1", folders.RootFolderID)
	}
	found := false
	for _, f := range folders.Folders {
		if f.Folder == 1 {
			t.Fatalf("root folder must not list itself: %+v", folders.Folders)
		}
		if f.Path == "AI-Inbox" {
			found = true
		}
	}
	if !found {
		t.Fatalf("AI-Inbox missing from root listing: %+v", folders.Folders)
	}

	res = callTool(t, session, "search_lessons", map[string]any{"query": "站点根正文"})
	out := decodeStructured[struct {
		Count   int `json:"count"`
		Lessons []struct {
			FolderPath string `json:"folder_path"`
		} `json:"lessons"`
	}](t, res)
	if out.Count != 1 || out.Lessons[0].FolderPath != "" {
		t.Fatalf("root search = %+v", out)
	}
}

// 永不过期的 token（ExpiresAt=0）必须能用；过期的仍然 401。
func TestMCPTokenExpirySemantics(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("课程")

	// ExpiresAt=0 → 不会过期
	forever := e.createMCPToken("forever", "folders:read lessons:read", root.ID, time.Unix(0, 0))
	sess := e.connectMCP(forever)
	if _, err := sess.ListTools(t.Context(), nil); err != nil {
		t.Fatalf("永不过期的 token 应该可用: %v", err)
	}

	// 明确过期的 token → 401（直接打 HTTP，别用 connectMCP：它在失败时会 Fatal）
	expired := e.createMCPToken("expired", "folders:read", root.ID, time.Now().Add(-time.Hour))
	req, err := http.NewRequest(http.MethodPost, e.base+"/mcp", strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+expired)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("过期 token = %d, want 401", resp.StatusCode)
	}
}
