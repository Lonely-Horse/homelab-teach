package server_test

import (
	"strings"
	"testing"
	"time"
)

// 站点根 token = 第二个管理员：人上传的课件也能改、能删（旧内容进版本/回收站）。
// 子目录 token 仍然只能动自己写的（另一个测试覆盖）。
func TestSiteAdminTokenFullCRUDOnAdminLessons(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("人建的课")
	pageID := e.uploadLesson(folderID, "shared.html", lessonWithTitle("人写的第 1 版"))

	tok := e.createMCPToken("admin-ai",
		"folders:read folders:create lessons:read lessons:write lessons:manage",
		1, time.Now().Add(time.Hour)) // root = 站点根
	sess := e.connectMCP(tok)

	// 1) 覆盖：允许，旧内容进版本
	res := callTool(t, sess, "upload_lesson", map[string]any{
		"folder_path": "人建的课",
		"filename":    "shared.html",
		"html":        lessonWithTitle("AI 改写版"),
	})
	if res.IsError {
		t.Fatalf("site-admin overwrite refused: %s", toolText(res))
	}
	page, err := e.store.PageContent(t.Context(), e.store.DB, folderID, "shared.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page.HTML), "AI 改写版") {
		t.Fatal("覆盖没有生效")
	}
	revs, err := e.store.Revisions(t.Context(), e.store.DB, pageID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 1 || revs[0].Title != "人写的第 1 版" {
		t.Fatalf("覆盖前的版本没留下: %+v", revs)
	}

	// 2) 改名
	res = callTool(t, sess, "rename_lesson", map[string]any{
		"folder_path": "人建的课", "filename": "shared.html", "new_filename": "renamed.html",
	})
	if res.IsError {
		t.Fatalf("rename refused: %s", toolText(res))
	}

	// 3) 移动
	res = callTool(t, sess, "move_lesson", map[string]any{
		"folder_path": "人建的课", "filename": "renamed.html", "to_folder_path": "归档",
	})
	if res.IsError {
		t.Fatalf("move refused: %s", toolText(res))
	}

	// 4) 删除：先归档再删
	out := decodeStructured[struct {
		Status     string `json:"status"`
		ArchivedTo string `json:"archived_to"`
	}](t, callTool(t, sess, "delete_lesson", map[string]any{
		"folder_path": "归档", "filename": "renamed.html",
	}))
	if out.Status != "deleted" || out.ArchivedTo == "" {
		t.Fatalf("delete = %+v", out)
	}
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM pages WHERE id = ?`, pageID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("删除没有生效")
	}
}

// 站点根 token 也能看/回滚人上传课件的版本。
func TestSiteAdminTokenCanRestoreAdminRevisions(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("人建的课")
	e.uploadLesson(folderID, "v.html", lessonWithTitle("第 1 版"))
	e.uploadLesson(folderID, "v.html", lessonWithTitle("第 2 版"))

	scoped := e.createMCPToken("scoped", "lessons:read lessons:write", 1, time.Now().Add(time.Hour))
	_ = scoped
	tok := e.createMCPToken("admin-ai", "lessons:read lessons:write lessons:manage", 1, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	list := decodeStructured[struct {
		Items []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}](t, callTool(t, sess, "list_lesson_revisions", map[string]any{"folder_path": "人建的课", "filename": "v.html"}))
	if len(list.Items) != 1 || list.Items[0].Title != "第 1 版" {
		t.Fatalf("revisions = %+v", list.Items)
	}
	res := callTool(t, sess, "restore_lesson_revision", map[string]any{
		"folder_path": "人建的课", "filename": "v.html", "revision_id": list.Items[0].ID,
	})
	if res.IsError {
		t.Fatalf("restore refused: %s", toolText(res))
	}
	page, err := e.store.PageContent(t.Context(), e.store.DB, folderID, "v.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page.HTML), "第 1 版") {
		t.Fatal("回滚没有生效")
	}
}
