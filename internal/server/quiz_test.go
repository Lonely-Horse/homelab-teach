package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// 这些 helper 只服务答题相关的测试，放在这里避免 server_test.go 继续膨胀。

func (e *testEnv) mustLogin() {
	e.t.Helper()
	resp := e.login(testPassword, "203.0.113.10")
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("login = %d", resp.StatusCode)
	}
}

func (e *testEnv) createFolder(name string) int64 {
	e.t.Helper()
	body := `{"parent_id":1,"name":` + strconv.Quote(name) + `}`
	resp := e.request(http.MethodPost, "/admin/api/folders", strings.NewReader(body), map[string]string{
		"Content-Type": "application/json",
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create folder = %d %s", resp.StatusCode, readAll(e.t, resp))
	}
	var out struct {
		ID int64 `json:"id"`
	}
	decode(e.t, resp, &out)
	return out.ID
}

func (e *testEnv) uploadLesson(folderID int64, filename, html string) string {
	e.t.Helper()
	body, ct := multipartBodyField(e.t, "file", map[string]string{
		"folder_id": strconv.FormatInt(folderID, 10),
	}, []filePart{{filename, html}})
	resp := e.request(http.MethodPost, "/admin/api/pages", body, map[string]string{"Content-Type": ct})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("upload = %d %s", resp.StatusCode, readAll(e.t, resp))
	}
	var out struct {
		ID string `json:"id"`
	}
	decode(e.t, resp, &out)
	return out.ID
}

func (e *testEnv) postJSON(path string, v any) *http.Response {
	e.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.request(http.MethodPost, path, bytes.NewReader(raw), map[string]string{
		"Content-Type": "application/json",
	})
}

const quizHTML = `<!doctype html><html><head><title>第 8 课 · next 数组</title></head>
<body><p>串 abab 的 next 数组是本节重点。</p></body></html>`

func quizBody(folderID int64, filename, qid string, correct bool) map[string]any {
	return map[string]any{
		"folder_id":    folderID,
		"filename":     filename,
		"qid":          qid,
		"correct":      correct,
		"answer":       "C",
		"question":     "串 abab 的 next 数组是？",
		"options":      []string{"0 1 2 3", "0 1 1 2", "0 1 0 1", "0 0 1 2"},
		"answer_index": 1,
	}
}

type pageContext struct {
	Mistakes int `json:"mistakes"`
	Items    []struct {
		QID         string   `json:"qid"`
		Question    string   `json:"question"`
		Options     []string `json:"options"`
		AnswerIndex int      `json:"answer_index"`
		LastAnswer  string   `json:"last_answer"`
		Wrongs      int      `json:"wrongs"`
		LastAt      int64    `json:"last_at"`
	} `json:"items"`
}

func TestQuizReportRequiresLogin(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	// 换一个没有 cookie 的客户端，模拟匿名访客。
	raw, _ := json.Marshal(quizBody(folderID, "08-quiz.html", "a1b2c3d4", false))
	resp, err := http.Post(e.base+"/admin/api/quiz", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous quiz report = %d, want 401", resp.StatusCode)
	}

	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM quiz_attempts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("quiz_attempts = %d, want 0（未登录不能写库）", n)
	}
}

func TestQuizReportAndMistakeAggregation(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	pageID := e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	for _, correct := range []bool{false, true} {
		if resp := e.postJSON("/admin/api/quiz", quizBody(folderID, "08-quiz.html", "a1b2c3d4", correct)); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("quiz report correct=%v = %d", correct, resp.StatusCode)
		}
	}

	// 最近一次答对 -> 不在待重做列表里。
	var ctx pageContext
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": folderID, "filename": "08-quiz.html"}), &ctx)
	if ctx.Mistakes != 0 || len(ctx.Items) != 0 {
		t.Fatalf("after correct attempt, mistakes = %+v, want none", ctx)
	}

	// 再答错 -> 回到列表，wrongs 累计 2，attempts 3。
	if resp := e.postJSON("/admin/api/quiz", quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("quiz report = %d", resp.StatusCode)
	}
	resp := e.postJSON("/admin/api/page-context", map[string]any{"folder_id": folderID, "filename": "08-quiz.html"})
	decode(t, resp, &ctx)
	if ctx.Mistakes != 1 || len(ctx.Items) != 1 {
		t.Fatalf("mistakes = %+v, want 1", ctx)
	}
	it := ctx.Items[0]
	if it.QID != "a1b2c3d4" || it.Wrongs != 2 || it.AnswerIndex != 1 || len(it.Options) != 4 {
		t.Fatalf("mistake item = %+v", it)
	}
	if it.LastAnswer != "C" {
		t.Fatalf("last_answer = %q, want C（最近一次作答选的项）", it.LastAnswer)
	}
	if it.Question != "串 abab 的 next 数组是？" {
		t.Fatalf("question snapshot = %q", it.Question)
	}

	// 历史不丢：三条记录都还在。
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM quiz_attempts WHERE page_id = ?`, pageID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("quiz_attempts = %d, want 3", n)
	}
}

// 错题列表里的「上次选 X」必须跟着最近一次作答走，不能停在第一次。
func TestMistakeShowsLatestAnswer(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	for _, answer := range []string{"A", "D"} {
		body := quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)
		body["answer"] = answer
		if resp := e.postJSON("/admin/api/quiz", body); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("quiz report answer=%s = %d", answer, resp.StatusCode)
		}
	}

	var ctx pageContext
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": folderID, "filename": "08-quiz.html"}), &ctx)
	if len(ctx.Items) != 1 {
		t.Fatalf("mistakes = %d, want 1", len(ctx.Items))
	}
	if it := ctx.Items[0]; it.LastAnswer != "D" || it.Wrongs != 2 {
		t.Fatalf("mistake = %+v, want last_answer=D wrongs=2", it)
	}
}

func TestQuizReportRejectsBadInput(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"qid 非十六进制", func() map[string]any {
			b := quizBody(folderID, "08-quiz.html", "XYZ", false)
			return b
		}(), http.StatusBadRequest},
		{"qid 过长", quizBody(folderID, "08-quiz.html", strings.Repeat("a", 65), false), http.StatusBadRequest},
		{"题干过长", func() map[string]any {
			b := quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)
			b["question"] = strings.Repeat("题", 2001)
			return b
		}(), http.StatusBadRequest},
		{"选项超过 8 项", func() map[string]any {
			b := quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)
			b["options"] = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
			return b
		}(), http.StatusBadRequest},
		{"answer_index 越界", func() map[string]any {
			b := quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)
			b["answer_index"] = 9
			return b
		}(), http.StatusBadRequest},
		{"课件不存在", quizBody(folderID, "nope.html", "a1b2c3d4", false), http.StatusNotFound},
	}
	for _, c := range cases {
		if resp := e.postJSON("/admin/api/quiz", c.body); resp.StatusCode != c.want {
			t.Fatalf("%s = %d, want %d", c.name, resp.StatusCode, c.want)
		}
	}

	// 单次上报超过 32KB。
	big := quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)
	big["answer"] = strings.Repeat("x", 40<<10)
	if resp := e.postJSON("/admin/api/quiz", big); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized report = %d, want 413", resp.StatusCode)
	}

	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM quiz_attempts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("quiz_attempts = %d, want 0（非法请求都不能写库）", n)
	}

	// 但「最长题干 + 8 项最长选项」必须过得去：中文 UTF-8 下约 18KB，
	// 早期的 8KB 上限会把这种合法上报 413 掉，等于静默丢记录。
	maxed := quizBody(folderID, "08-quiz.html", "aa11bb22", true)
	maxed["question"] = strings.Repeat("题", 2000)
	maxed["options"] = []string{
		strings.Repeat("选", 500), strings.Repeat("选", 500), strings.Repeat("选", 500), strings.Repeat("选", 500),
		strings.Repeat("选", 500), strings.Repeat("选", 500), strings.Repeat("选", 500), strings.Repeat("选", 500),
	}
	maxed["answer_index"] = 7
	if resp := e.postJSON("/admin/api/quiz", maxed); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("max-size but valid report = %d, want 204", resp.StatusCode)
	}
}

func TestQuizReportKeepsSnapshotWhenQuestionOmitted(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	if resp := e.postJSON("/admin/api/quiz", quizBody(folderID, "08-quiz.html", "a1b2c3d4", false)); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("full report = %d", resp.StatusCode)
	}
	// 后续上报没带题干（老页面缓存 / 非标准客户端），不能让错题列表变成空白。
	sparse := map[string]any{
		"folder_id": folderID,
		"filename":  "08-quiz.html",
		"qid":       "a1b2c3d4",
		"correct":   false,
	}
	if resp := e.postJSON("/admin/api/quiz", sparse); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("sparse report = %d", resp.StatusCode)
	}

	var ctx pageContext
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": folderID, "filename": "08-quiz.html"}), &ctx)
	if ctx.Mistakes != 1 {
		t.Fatalf("mistakes = %d, want 1", ctx.Mistakes)
	}
	it := ctx.Items[0]
	if it.Question == "" || it.AnswerIndex != 1 || len(it.Options) != 4 {
		t.Fatalf("snapshot lost after a report without question: %+v", it)
	}
	if it.Wrongs != 2 {
		t.Fatalf("wrongs = %d, want 2", it.Wrongs)
	}
}

func TestPageContextRecordsOneViewPerDay(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	pageID := e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	for i := 0; i < 3; i++ {
		resp := e.postJSON("/admin/api/page-context", map[string]any{"folder_id": folderID, "filename": "08-quiz.html"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("page-context = %d", resp.StatusCode)
		}
	}
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM page_views WHERE page_id = ?`, pageID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("page_views = %d, want 1（同一天只记一条）", n)
	}
}

func TestPageContextRequiresLogin(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	raw, _ := json.Marshal(map[string]any{"folder_id": folderID, "filename": "08-quiz.html"})
	resp, err := http.Post(e.base+"/admin/api/page-context", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous page-context = %d, want 401", resp.StatusCode)
	}
}

func TestQuizReportRateLimitPerSession(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "08-quiz.html", quizHTML)

	body := quizBody(folderID, "08-quiz.html", "a1b2c3d4", true)
	var last int
	for i := 0; i < 121; i++ {
		resp := e.postJSON("/admin/api/quiz", body)
		last = resp.StatusCode
		if i < 120 && resp.StatusCode != http.StatusNoContent {
			t.Fatalf("request %d = %d, want 204", i+1, resp.StatusCode)
		}
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("121st request = %d, want 429", last)
	}
}
