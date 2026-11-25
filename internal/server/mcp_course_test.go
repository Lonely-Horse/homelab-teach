package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

type courseMetaOut struct {
	FolderID       int64  `json:"folder_id"`
	FolderPath     string `json:"folder_path"`
	CourseFolderID int64  `json:"course_folder_id"`
	CoursePath     string `json:"course_path"`
	Mission        string `json:"mission"`
	Notes          string `json:"notes"`
	NotesBy        string `json:"notes_by"`
	UpdatedAt      int64  `json:"updated_at"`
	Records        []struct {
		ID        int64  `json:"id"`
		Author    string `json:"author"`
		Body      string `json:"body"`
		CreatedAt int64  `json:"created_at"`
	} `json:"records"`
}

func TestMCPCourseMetaReadAndNotesWrite(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("数构")
	// 人在后台写 MISSION（AI 没有这个能力）。
	if resp := e.putCourse(root.ID, "把数据结构补到能闭卷写出来的程度", "教材：严蔚敏"); resp.StatusCode != http.StatusOK {
		t.Fatalf("put course = %d %s", resp.StatusCode, readAll(t, resp))
	}

	tok := e.createMCPToken("reader", "folders:read folders:write lessons:write", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	// get_course_meta 能读到 MISSION 和说明。
	out := decodeStructured[courseMetaOut](t, callTool(t, sess, "get_course_meta", map[string]any{"folder_path": ""}))
	if out.CourseFolderID != root.ID || out.Mission == "" || out.Notes != "教材：严蔚敏" {
		t.Fatalf("course meta = %+v", out)
	}
	if out.FolderPath != "" || out.CoursePath != "" {
		t.Fatalf("paths at token root should be empty: %+v", out)
	}

	// 写 MISSION 必须被拒绝，而且要说清原因（FR-6 验收 2）。
	res := callTool(t, sess, "set_course_meta", map[string]any{"folder_path": "", "notes": "x", "mission": "AI 想改 MISSION"})
	if !res.IsError {
		t.Fatalf("set_course_meta with mission = %s, want error", toolText(res))
	}
	if !strings.Contains(toolText(res), "mission is human-only") {
		t.Fatalf("error text = %q, want mission is human-only", toolText(res))
	}

	// 只写说明：允许，来源标 AI。
	set := decodeStructured[struct {
		Status  string `json:"status"`
		Notes   string `json:"notes"`
		NotesBy string `json:"notes_by"`
	}](t, callTool(t, sess, "set_course_meta", map[string]any{"folder_path": "", "notes": "第 3 章下周开始"}))
	if set.Status != "updated" || set.NotesBy != "ai" || set.Notes != "第 3 章下周开始" {
		t.Fatalf("set notes = %+v", set)
	}

	// 后台能看到 AI 写的说明，并且来源标注是 AI（FR-7 验收 2）。
	got := e.getCourse(root.ID)
	if got.Notes != "第 3 章下周开始" || got.NotesBy != "ai" {
		t.Fatalf("admin view notes = %q by %q", got.Notes, got.NotesBy)
	}
	if got.Mission == "" {
		t.Fatal("AI notes write must not clear MISSION")
	}
}

func TestMCPLearningRecords(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("计算机网络")
	e.putCourse(root.ID, "把 TCP 那章啃下来", "")

	tok := e.createMCPToken("writer", "folders:read lessons:write", root.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	// 空内容和超长都拒。
	for _, body := range []string{"   ", strings.Repeat("记", 8001)} {
		res := callTool(t, sess, "append_learning_record", map[string]any{"folder_path": "", "body": body})
		if !res.IsError {
			t.Fatalf("append %q = %s, want error", body[:min(len(body), 6)], toolText(res))
		}
	}

	app := decodeStructured[struct {
		ID     int64  `json:"id"`
		Author string `json:"author"`
	}](t, callTool(t, sess, "append_learning_record", map[string]any{
		"folder_path": "",
		"body":        "今天学完 2.3，序号和 ACK 搞清楚了，窗口那块没懂",
	}))
	if app.ID == 0 || app.Author != "ai" {
		t.Fatalf("append = %+v", app)
	}

	// 人也写一条，列表里能区分作者（FR-8 验收 1、2）。
	if resp := e.postJSON("/admin/api/courses/"+itoa(root.ID)+"/records", map[string]any{"body": "我自己记一条"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("human record = %d", resp.StatusCode)
	}

	list := decodeStructured[struct {
		Count   int `json:"count"`
		Records []struct {
			Author string `json:"author"`
			Body   string `json:"body"`
		} `json:"records"`
	}](t, callTool(t, sess, "list_learning_records", map[string]any{"folder_path": "", "limit": 10}))
	if list.Count != 2 || len(list.Records) != 2 {
		t.Fatalf("records = %+v", list)
	}
	authors := map[string]bool{}
	for _, r := range list.Records {
		authors[r.Author] = true
	}
	if !authors["ai"] || !authors["human"] {
		t.Fatalf("authors = %v, want both ai and human", authors)
	}

	// 只追加：工具列表里没有任何改/删学习记录的工具（FR-8 验收 3）。
	tools, err := sess.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if !strings.Contains(tl.Name, "learning_record") {
			continue
		}
		if tl.Name != "append_learning_record" && tl.Name != "list_learning_records" {
			t.Fatalf("unexpected learning-record tool %q: records must be append-only", tl.Name)
		}
	}
}

func TestMCPCourseRequiresScopeAndRoot(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	root := e.mcpRoot("有课程")
	e.putCourse(root.ID, "目标", "")

	// 只有读权限：写说明和追加记录都要被挡。
	reader := e.createMCPToken("reader", "folders:read", root.ID, time.Now().Add(time.Hour))
	rs := e.connectMCP(reader)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"set_course_meta", map[string]any{"folder_path": "", "notes": "x"}},
		{"append_learning_record", map[string]any{"folder_path": "", "body": "x"}},
	} {
		res := callTool(t, rs, c.tool, c.args)
		if !res.IsError || !strings.Contains(toolText(res), "scope") {
			t.Fatalf("%s without write scope = %s, want scope error", c.tool, toolText(res))
		}
	}

	// 没有 MISSION 的目录不属于任何课程：四个工具都要明确报错，而不是静默写空数据。
	plain := e.mcpRoot("没课程")
	ptok := e.createMCPToken("plain", "folders:read folders:write lessons:write", plain.ID, time.Now().Add(time.Hour))
	ps := e.connectMCP(ptok)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_course_meta", map[string]any{"folder_path": ""}},
		{"set_course_meta", map[string]any{"folder_path": "", "notes": "x"}},
		{"append_learning_record", map[string]any{"folder_path": "", "body": "x"}},
		{"list_learning_records", map[string]any{"folder_path": ""}},
	} {
		res := callTool(t, ps, c.tool, c.args)
		if !res.IsError || !strings.Contains(toolText(res), "not part of a course") {
			t.Fatalf("%s without course root = %s, want not-part-of-a-course error", c.tool, toolText(res))
		}
	}

	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM learning_records`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("learning_records = %d, want 0（没有课程根时不能写）", n)
	}
}

func TestMCPCourseSubtreeIsolation(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	inside := e.mcpRoot("课程A")
	insideChild := e.mcpRoot("课程A/第1章")
	_ = insideChild
	outside := e.mcpRoot("课程B")
	e.putCourse(inside.ID, "A 的目标", "")
	e.putCourse(outside.ID, "B 的目标", "")

	if resp := e.postJSON("/admin/api/courses/"+itoa(inside.ID)+"/records", map[string]any{"body": "A 的记录"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("record = %d", resp.StatusCode)
	}
	if resp := e.postJSON("/admin/api/courses/"+itoa(outside.ID)+"/records", map[string]any{"body": "B 的记录"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("record = %d", resp.StatusCode)
	}

	tok := e.createMCPToken("a-only", "folders:read lessons:write", inside.ID, time.Now().Add(time.Hour))
	sess := e.connectMCP(tok)

	list := decodeStructured[struct {
		Count   int `json:"count"`
		Records []struct {
			Body string `json:"body"`
		} `json:"records"`
	}](t, callTool(t, sess, "list_learning_records", map[string]any{}))
	if list.Count != 1 || list.Records[0].Body != "A 的记录" {
		t.Fatalf("records = %+v, want only course A", list)
	}

	// 越界路径直接报错，不能读到别的课程。
	res := callTool(t, sess, "get_course_meta", map[string]any{"folder_path": "../课程B"})
	if !res.IsError {
		t.Fatalf("cross-root path = %s, want error", toolText(res))
	}
}
