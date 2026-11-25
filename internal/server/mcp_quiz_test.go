package server_test

import (
	"strings"
	"testing"
	"time"
)

func TestMCPGetLessonRequiresContentScopeAndAudits(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("course")
	pageID := e.uploadLesson(root.ID, "01.html", quizHTML)

	// 只有 lessons:read 的 token 读不了正文。
	noContent := e.createMCPToken("no-content", "folders:read lessons:read", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(noContent)
	res := callTool(t, sess, "get_lesson", map[string]any{"folder_path": "", "filename": "01.html"})
	if !res.IsError || !strings.Contains(toolText(res), "lessons:content") {
		t.Fatalf("get_lesson without lessons:content = %v, want scope error", toolText(res))
	}

	reader := e.createMCPToken("reader", "lessons:read lessons:content", root.ID, time.Now().Add(time.Hour))
	rs := e.connectMCP(reader)
	out := decodeStructured[struct {
		PageID   string `json:"page_id"`
		Filename string `json:"filename"`
		Title    string `json:"title"`
		BodyText string `json:"body_text"`
	}](t, callTool(t, rs, "get_lesson", map[string]any{"folder_path": "", "filename": "01.html"}))

	if out.PageID != pageID || out.Filename != "01.html" {
		t.Fatalf("get_lesson meta = %+v", out)
	}
	if !strings.Contains(out.BodyText, "串 abab 的 next 数组是本节重点") {
		t.Fatalf("body_text missing prose: %q", out.BodyText)
	}
	for _, banned := range []string{"<p>", "<script", "<html"} {
		if strings.Contains(out.BodyText, banned) {
			t.Fatalf("body_text contains %q: %q", banned, out.BodyText)
		}
	}

	// 每次读正文都要留审计。
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM mcp_audit WHERE tool = 'get_lesson' AND page_id = ?`, pageID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("audit rows = %d, want 1", n)
	}

	// 子树外的课件读不到。
	other := e.mcpRoot("other")
	e.uploadLesson(other.ID, "02.html", quizHTML)
	res = callTool(t, rs, "get_lesson", map[string]any{"folder_path": "", "filename": "02.html"})
	if !res.IsError || !strings.Contains(toolText(res), "not found") {
		t.Fatalf("get_lesson outside root = %v, want not found", toolText(res))
	}
}

func TestMCPListQuizMistakes(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("course")
	pageA := e.uploadLesson(root.ID, "01.html", quizHTML)
	sibling := e.mcpRoot("other")
	pageB := e.uploadLesson(sibling.ID, "02.html", quizHTML)

	// 两份课件各错一次：token 根是 course，只应看到 pageA。
	if resp := e.postJSON("/admin/api/quiz", quizBody(root.ID, "01.html", "a1b2c3d4", false)); resp.StatusCode != 204 {
		t.Fatalf("quiz A = %d", resp.StatusCode)
	}
	if resp := e.postJSON("/admin/api/quiz", quizBody(sibling.ID, "02.html", "deadbeef", false)); resp.StatusCode != 204 {
		t.Fatalf("quiz B = %d", resp.StatusCode)
	}

	tok := e.createMCPToken("reader", "lessons:read", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	type mistakesOut struct {
		Count    int `json:"count"`
		Mistakes []struct {
			PageID   string   `json:"page_id"`
			Filename string   `json:"filename"`
			QID      string   `json:"qid"`
			Question string   `json:"question"`
			Options  []string `json:"options"`
			Wrongs   int      `json:"wrongs"`
		} `json:"mistakes"`
	}
	out := decodeStructured[mistakesOut](t, callTool(t, sess, "list_quiz_mistakes", map[string]any{}))
	if out.Count != 1 || len(out.Mistakes) != 1 {
		t.Fatalf("mistakes = %+v, want only the lesson inside the token root", out)
	}
	got := out.Mistakes[0]
	if got.PageID != pageA || got.PageID == pageB || got.QID != "a1b2c3d4" || got.Wrongs != 1 {
		t.Fatalf("mistake = %+v (pageA=%s pageB=%s)", got, pageA, pageB)
	}
	if got.Question == "" || len(got.Options) != 4 {
		t.Fatalf("question snapshot missing: %+v", got)
	}

	// 最近一次答对之后就消失，但历史还在。
	if resp := e.postJSON("/admin/api/quiz", quizBody(root.ID, "01.html", "a1b2c3d4", true)); resp.StatusCode != 204 {
		t.Fatalf("quiz fix = %d", resp.StatusCode)
	}
	out = decodeStructured[mistakesOut](t, callTool(t, sess, "list_quiz_mistakes", map[string]any{}))
	if out.Count != 0 {
		t.Fatalf("after latest correct attempt mistakes = %+v, want 0", out)
	}
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM quiz_attempts WHERE page_id = ?`, pageA).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("history rows = %d, want 2", n)
	}

	// 不存在的路径直接报错，不能静默返回空列表。
	res := callTool(t, sess, "list_quiz_mistakes", map[string]any{"folder_path": "不存在/子目录"})
	if !res.IsError {
		t.Fatalf("missing folder_path should fail, got %s", toolText(res))
	}
}
