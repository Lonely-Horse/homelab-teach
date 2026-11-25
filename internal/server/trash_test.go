package server_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (e *testEnv) trashDir() string { return filepath.Join(filepath.Dir(e.dbPath), "trash") }

func (e *testEnv) onlyTrashFile(t *testing.T) (string, map[string]any) {
	t.Helper()
	entries, err := os.ReadDir(e.trashDir())
	if err != nil {
		t.Fatalf("读回收站失败: %v", err)
	}
	var html string
	for _, en := range entries {
		if strings.HasSuffix(en.Name(), ".html") {
			if html != "" {
				t.Fatalf("回收站里有多份归档: %s 和 %s", html, en.Name())
			}
			html = en.Name()
		}
	}
	if html == "" {
		t.Fatal("删除后没有归档文件")
	}
	base := strings.TrimSuffix(html, ".html")
	raw, err := os.ReadFile(filepath.Join(e.trashDir(), base+".json"))
	if err != nil {
		t.Fatalf("归档缺少元数据: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(e.trashDir(), html), meta
}

// MCP 删除：先归档再删，正文和来源都可追溯。
func TestMCPDeleteArchivesFirst(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("AI-Inbox")
	tok := e.createMCPToken("writer", "folders:read folders:create lessons:read lessons:write lessons:manage", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	html := lessonWithTitle("AI 要删的课件")
	if res := callTool(t, sess, "upload_lesson", map[string]any{"folder_path": "", "filename": "del.html", "html": html}); res.IsError {
		t.Fatalf("upload: %s", toolText(res))
	}
	out := decodeStructured[struct {
		Status     string `json:"status"`
		ArchivedTo string `json:"archived_to"`
	}](t, callTool(t, sess, "delete_lesson", map[string]any{"folder_path": "", "filename": "del.html"}))
	if out.Status != "deleted" || out.ArchivedTo == "" {
		t.Fatalf("delete = %+v", out)
	}

	path, meta := e.onlyTrashFile(t)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != html {
		t.Fatal("归档内容与删除前不一致")
	}
	if !strings.HasPrefix(meta["actor"].(string), "mcp:") {
		t.Fatalf("actor = %v, want mcp:<token id>", meta["actor"])
	}
	if meta["filename"] != "del.html" {
		t.Fatalf("meta filename = %v", meta["filename"])
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("归档权限 = %o, want 600", perm)
	}

	// 课件确实删了，但归档还在
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM pages WHERE filename = 'del.html'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("课件没被删除")
	}
}

// 后台删除同样先归档；递归删目录会把子树里的课件逐个归档。
func TestAdminDeleteArchives(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	parent := e.createFolder("数构")
	child := e.createFolder("第1章")
	e.request(http.MethodPatch, "/admin/api/folders/"+itoa(child),
		strings.NewReader(`{"parent_id":`+itoa(parent)+`}`),
		map[string]string{"Content-Type": "application/json"})
	pageA := e.uploadLesson(parent, "a.html", lessonWithTitle("A"))
	e.uploadLesson(child, "b.html", lessonWithTitle("B"))

	// 单删
	if resp := e.request(http.MethodDelete, "/admin/api/pages/"+pageA, nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete page = %d", resp.StatusCode)
	}
	path, meta := e.onlyTrashFile(t)
	if meta["actor"] != "admin" {
		t.Fatalf("actor = %v", meta["actor"])
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	// 递归删目录：子树里剩的 1 份课件也要归档
	resp := e.request(http.MethodDelete, "/admin/api/folders/"+itoa(parent)+"?recursive=1", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete folder = %d %s", resp.StatusCode, readAll(t, resp))
	}
	var del struct {
		Archived int `json:"archived_pages"`
	}
	decode(t, resp, &del)
	if del.Archived != 1 {
		t.Fatalf("archived_pages = %d, want 1", del.Archived)
	}
	entries, err := os.ReadDir(e.trashDir())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, en := range entries {
		if strings.HasSuffix(en.Name(), ".html") {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("回收站文件 = %d, want 2", count)
	}
}

// 归档失败必须拒绝删除（宁可删不掉，也不能丢内容）。
func TestDeleteRefusedWhenArchiveFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 无视目录权限，无法模拟归档失败")
	}
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	pageID := e.uploadLesson(folderID, "a.html", lessonWithTitle("A"))

	trash := e.trashDir()
	if err := os.MkdirAll(trash, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(trash, 0o700) })

	resp := e.request(http.MethodDelete, "/admin/api/pages/"+pageID, nil, nil)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("归档失败时删除返回 %d，want 500", resp.StatusCode)
	}
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM pages WHERE id = ?`, pageID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("归档失败却把课件删了")
	}
}
