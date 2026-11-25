package server_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 同一课件连续上传 4 次 → 看到 3 个历史版本（FR-12 验收 1）。
func TestLessonRevisionsKeptAndRestored(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")

	v1 := lessonWithTitle("第 1 版")
	v2 := lessonWithTitle("第 2 版")
	pageID := e.uploadLesson(folderID, "01.html", v1)
	e.uploadLesson(folderID, "01.html", v2)
	e.uploadLesson(folderID, "01.html", lessonWithTitle("第 3 版"))
	e.uploadLesson(folderID, "01.html", lessonWithTitle("第 4 版"))

	resp := e.request(http.MethodGet, "/admin/api/pages/"+pageID+"/revisions", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revisions = %d", resp.StatusCode)
	}
	var list struct {
		Items []struct {
			ID    int64 `json:"id"`
			Title string
			Size  int64
		} `json:"items"`
	}
	decode(t, resp, &list)
	if len(list.Items) != 3 {
		t.Fatalf("revisions = %d, want 3（每份课件留 3 版）", len(list.Items))
	}
	if list.Items[0].Title != "第 3 版" || list.Items[2].Title != "第 1 版" {
		t.Fatalf("revision order = %+v", list.Items)
	}

	// 回滚到「第 2 版」需要先找到它：上面列表里第 2 版是 items[1]。
	target := list.Items[1]
	if target.Title != "第 2 版" {
		t.Fatalf("target revision = %q", target.Title)
	}
	resp = e.request(http.MethodPost,
		"/admin/api/pages/"+pageID+"/restore/"+strconv.FormatInt(target.ID, 10), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore = %d %s", resp.StatusCode, readAll(t, resp))
	}

	// 内容要真的回到第 2 版。
	got := e.pageHTML(folderID, "01.html")
	if got != v2 {
		t.Fatalf("after restore html mismatch:\n got %q\nwant %q", got, v2)
	}

	// 回滚本身也存了一版：现在最新的一版是回滚前的内容（第 4 版）。
	resp = e.request(http.MethodGet, "/admin/api/pages/"+pageID+"/revisions", nil, nil)
	decode(t, resp, &list)
	if len(list.Items) != 3 || list.Items[0].Title != "第 4 版" {
		t.Fatalf("after restore revisions = %+v, want newest = 第 4 版", list.Items)
	}

	// 再回滚一次能回到回滚前（第 4 版）。
	resp = e.request(http.MethodPost,
		"/admin/api/pages/"+pageID+"/restore/"+strconv.FormatInt(list.Items[0].ID, 10), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore back = %d", resp.StatusCode)
	}
	if got := e.pageHTML(folderID, "01.html"); got != lessonWithTitle("第 4 版") {
		t.Fatal("restore is not reversible")
	}

	// 版本不存在 / 课件不存在
	if r := e.request(http.MethodPost, "/admin/api/pages/"+pageID+"/restore/999999", nil, nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("restore missing revision = %d, want 404", r.StatusCode)
	}
	if r := e.request(http.MethodGet, "/admin/api/pages/nope/revisions", nil, nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("revisions missing page = %d, want 404", r.StatusCode)
	}
}

func TestExportContainsLearningDataOnly(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.putCourse(folderID, "目标", "说明")
	e.uploadLesson(folderID, "01.html", lessonWithTitle("第 1 课"))
	if resp := e.postJSON("/admin/api/quiz", quizBody(folderID, "01.html", "a1b2c3d4", false)); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("quiz = %d", resp.StatusCode)
	}
	if resp := e.postJSON("/admin/api/courses/"+itoa(folderID)+"/records", map[string]any{"body": "一条记录"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("record = %d", resp.StatusCode)
	}

	resp := e.request(http.MethodGet, "/admin/api/export", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export = %d", resp.StatusCode)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	raw := readAll(t, resp)
	var out struct {
		Version         int   `json:"version"`
		ExportedAt      int64 `json:"exported_at"`
		Folders         []any `json:"folders"`
		CourseMeta      []any `json:"course_meta"`
		LearningRecords []struct {
			Author string `json:"author"`
			Body   string `json:"body"`
		} `json:"learning_records"`
		QuizAttempts []struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
			Correct  bool     `json:"correct"`
		} `json:"quiz_attempts"`
		Pages []struct {
			Filename string `json:"filename"`
			Title    string `json:"title"`
		} `json:"pages"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("export json: %v", err)
	}
	if out.Version != 1 || out.ExportedAt == 0 {
		t.Fatalf("header = %+v", out)
	}
	if len(out.CourseMeta) != 1 || len(out.LearningRecords) != 1 || len(out.QuizAttempts) != 1 || len(out.Pages) != 1 {
		t.Fatalf("export counts: meta=%d records=%d attempts=%d pages=%d",
			len(out.CourseMeta), len(out.LearningRecords), len(out.QuizAttempts), len(out.Pages))
	}
	if out.QuizAttempts[0].Question == "" || len(out.QuizAttempts[0].Options) != 4 {
		t.Fatalf("quiz attempt snapshot missing: %+v", out.QuizAttempts[0])
	}
	// 不能带课件 HTML（能重新生成）与答题 IP。
	for _, banned := range []string{"<html", "<!doctype", `"html"`, `"ip"`} {
		if strings.Contains(raw, banned) {
			t.Fatalf("export contains %q", banned)
		}
	}
}

func TestBackupFileIsOwnerOnly(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	resp := e.request(http.MethodPost, "/admin/api/backup", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("backup = %d %s", resp.StatusCode, readAll(t, resp))
	}
	var out struct {
		File string `json:"file"`
	}
	decode(t, resp, &out)
	path := filepath.Join(filepath.Dir(e.dbPath), out.File)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("backup file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup perm = %o, want 600（FR-14 验收 3）", perm)
	}
}

// SR-9：500 响应不能带 SQL 语句、文件路径或原始错误。
func TestInternalErrorDoesNotLeak(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	// 把表删掉，让「认证之后」的查询必然失败（关库会先卡在认证那一步）。
	if _, err := e.store.DB.Exec(`DROP TABLE pages`); err != nil {
		t.Fatal(err)
	}

	resp := e.request(http.MethodGet, "/admin/api/pages?folder_id=1", nil, nil)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("closed db = %d, want 500", resp.StatusCode)
	}
	body := readAll(t, resp)
	for _, banned := range []string{"sql", "SELECT", "no such table", ".db", "/home/", "goroutine"} {
		if strings.Contains(body, banned) {
			t.Fatalf("500 body leaks %q: %s", banned, body)
		}
	}
}

// pageHTML 直接从库里取课件正文：比再走一遍 HTTP 更能证明「回滚真的写了库」。
func (e *testEnv) pageHTML(folderID int64, filename string) string {
	e.t.Helper()
	p, err := e.store.PageContent(e.t.Context(), e.store.DB, folderID, filename)
	if err != nil {
		e.t.Fatalf("read page html: %v", err)
	}
	return string(p.HTML)
}
