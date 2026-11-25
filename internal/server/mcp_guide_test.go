package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// L1：客户端 initialize 时就收到规范精简版（FR-11 验收 1）。
func TestMCPInstructionsCarryGuideBrief(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("课程")
	tok := e.createMCPToken("reader", "folders:read lessons:read", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	init := sess.InitializeResult()
	if init == nil || init.Instructions == "" {
		t.Fatal("initialize 没有下发 instructions")
	}
	for _, want := range []string{"课件写作规范", "三条硬约束", "get_lesson_guide", "window.__teach.report"} {
		if !strings.Contains(init.Instructions, want) {
			t.Fatalf("instructions 缺少 %q", want)
		}
	}
}

// L2 / L3 / L4 都能拿到同一份规范（FR-11 验收 2）。
func TestMCPGuideResourcePromptAndTool(t *testing.T) {
	e := newTestEnv(t)
	root := e.mcpRoot("课程")
	tok := e.createMCPToken("reader", "folders:read lessons:read", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	res, err := sess.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range res.Resources {
		if r.URI == "teach://guide/lesson-format" {
			found = true
		}
	}
	if !found {
		t.Fatalf("resource 未注册: %+v", res.Resources)
	}

	read, err := sess.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "teach://guide/lesson-format"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Contents) != 1 || !strings.Contains(read.Contents[0].Text, testLessonGuide[:20]) {
		t.Fatalf("resource 内容不对: %+v", read.Contents)
	}

	prompts, err := sess.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var hasWrite bool
	for _, p := range prompts.Prompts {
		if p.Name == "write_lesson" {
			hasWrite = true
		}
	}
	if !hasWrite {
		t.Fatalf("prompt write_lesson 未注册: %+v", prompts.Prompts)
	}

	got, err := sess.GetPrompt(t.Context(), &mcp.GetPromptParams{
		Name:      "write_lesson",
		Arguments: map[string]string{"topic": "KMP 的 next 表", "lesson_number": "03", "folder_path": "数据结构/第3章"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 {
		t.Fatalf("prompt messages = %d", len(got.Messages))
	}
	text := got.Messages[0].Content.(*mcp.TextContent).Text
	for _, want := range []string{"KMP 的 next 表", "第 03 课", "数据结构/第3章"} {
		if !strings.Contains(text, want) {
			t.Fatalf("prompt 缺少 %q: %s", want, text)
		}
	}

	out := decodeStructured[struct {
		Guide string `json:"guide"`
		URI   string `json:"uri"`
		Bytes int    `json:"bytes"`
	}](t, callTool(t, sess, "get_lesson_guide", map[string]any{}))
	if out.URI != "teach://guide/lesson-format" || out.Guide != testLessonGuide || out.Bytes != len(testLessonGuide) {
		t.Fatalf("tool guide = %+v", out)
	}
}

// 规范页面不依赖 MCP 也能看（FR-11 验收 4）。
func TestGuidePageIsPublicAndEscaped(t *testing.T) {
	e := newTestEnv(t)
	resp := e.request(http.MethodGet, "/guide", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/guide = %d", resp.StatusCode)
	}
	body := readAll(t, resp)
	if !strings.Contains(body, "课件写作规范") {
		t.Fatal("/guide 没有规范内容")
	}
	// 规范里的 <style> 之类必须被转义，不能当成页面标签执行。
	if strings.Contains(body, "<style>/* 样式必须内联 */</style>") {
		t.Fatal("/guide 直接把规范当 HTML 渲染了")
	}
	if !strings.Contains(body, "&lt;style&gt;") {
		t.Fatal("/guide 没有转义 HTML 标记")
	}
}

// MCP 的版本工具：只对 source=mcp 的课件可用（FR-12）。
func TestMCPLessonRevisions(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("AI-Inbox")
	tok := e.createMCPToken("writer", "folders:read folders:create lessons:read lessons:write lessons:manage", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	v1 := lessonWithTitle("AI 第 1 版")
	v2 := lessonWithTitle("AI 第 2 版")
	v3 := lessonWithTitle("AI 第 3 版")
	for _, html := range []string{v1, v2, v3} {
		res := callTool(t, sess, "upload_lesson", map[string]any{
			"folder_path": "", "filename": "ai.html", "html": html,
		})
		if res.IsError {
			t.Fatalf("upload: %s", toolText(res))
		}
	}

	list := decodeStructured[struct {
		PageID   string `json:"page_id"`
		Filename string `json:"filename"`
		Items    []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
			Size  int64  `json:"size"`
		} `json:"items"`
	}](t, callTool(t, sess, "list_lesson_revisions", map[string]any{"folder_path": "", "filename": "ai.html"}))
	if len(list.Items) != 2 {
		t.Fatalf("revisions = %d, want 2（第 2、1 版）", len(list.Items))
	}
	if list.Items[0].Title != "AI 第 2 版" {
		t.Fatalf("newest revision = %q", list.Items[0].Title)
	}

	restored := decodeStructured[struct {
		Status     string `json:"status"`
		RevisionID int64  `json:"revision_id"`
	}](t, callTool(t, sess, "restore_lesson_revision", map[string]any{
		"folder_path": "", "filename": "ai.html", "revision_id": list.Items[1].ID,
	}))
	if restored.Status != "restored" || restored.RevisionID != list.Items[1].ID {
		t.Fatalf("restore = %+v", restored)
	}

	page, err := e.store.PageContent(t.Context(), e.store.DB, root.ID, "ai.html")
	if err != nil {
		t.Fatal(err)
	}
	if string(page.HTML) != v1 {
		t.Fatalf("restored html mismatch: got %q", string(page.HTML))
	}

	// 人上传的课件：MCP 连版本都看不到（FR-12「AI 只能查看和回滚自己上传的」）。
	e.uploadLesson(root.ID, "human.html", lessonWithTitle("人写的"))
	res := callTool(t, sess, "list_lesson_revisions", map[string]any{"folder_path": "", "filename": "human.html"})
	if !res.IsError || !strings.Contains(toolText(res), "source=mcp") {
		t.Fatalf("list human revisions = %s, want rejection", toolText(res))
	}
	res = callTool(t, sess, "restore_lesson_revision", map[string]any{
		"folder_path": "", "filename": "human.html", "revision_id": 1,
	})
	if !res.IsError || !strings.Contains(toolText(res), "source=mcp") {
		t.Fatalf("restore human lesson = %s, want rejection", toolText(res))
	}

	// 版本不存在
	res = callTool(t, sess, "restore_lesson_revision", map[string]any{
		"folder_path": "", "filename": "ai.html", "revision_id": 999999,
	})
	if !res.IsError || !strings.Contains(toolText(res), "revision not found") {
		t.Fatalf("restore missing revision = %s", toolText(res))
	}
}

// FR-13：只出现在题干里的词也能搜到课件。
func TestSearchMatchesQuestionText(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	folderID := e.createFolder("数构")
	e.uploadLesson(folderID, "01.html", lessonWithTitle("第 1 课"))
	body := quizBody(folderID, "01.html", "a1b2c3d4", false)
	body["question"] = "KMP 的 prefix 函数为什么从 -1 开始"
	if resp := e.postJSON("/admin/api/quiz", body); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("quiz = %d", resp.StatusCode)
	}
	// 让课件公开，走匿名搜索链路。
	if resp := e.request(http.MethodPatch, "/admin/api/folders/"+itoa(folderID),
		strings.NewReader(`{"is_public":1}`),
		map[string]string{"Content-Type": "application/json"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("publish = %d", resp.StatusCode)
	}

	resp := e.request(http.MethodGet, "/api/search?q=prefix%20%E5%87%BD%E6%95%B0", nil, nil)
	var sr struct {
		Count int `json:"count"`
		Hits  []struct {
			Title string `json:"title"`
			Body  string `json:"snippet"`
		} `json:"hits"`
	}
	decode(t, resp, &sr)
	if sr.Count == 0 {
		t.Fatal("题干里的词搜不到课件（FR-13）")
	}
	// 结果仍然只有元数据 + 摘要，不返回正文或题干全文。
	raw := readAll(t, e.request(http.MethodGet, "/api/search?q=prefix", nil, nil))
	if strings.Contains(raw, "body_text") || strings.Contains(raw, `"html"`) || strings.Contains(raw, "<html") {
		t.Fatalf("search 返回了正文: %s", raw)
	}

	// MCP 搜索同样覆盖题干。
	tok := e.createMCPToken("reader", "lessons:read", 1, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)
	res := decodeStructured[struct {
		Count int `json:"count"`
	}](t, callTool(t, sess, "search_lessons", map[string]any{"query": "prefix 函数"}))
	if res.Count == 0 {
		t.Fatal("MCP search_lessons 没覆盖题干")
	}
}
