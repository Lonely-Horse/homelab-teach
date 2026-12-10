package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// lessonWithTitle 生成内容互不相同的课件：同目录同内容会被上传去重（skipped），
// 测试里要两份不同的课件就必须让 HTML 不同。
func lessonWithTitle(title string) string {
	return "<!doctype html><html><head><meta charset=\"utf-8\"><title>" + title +
		"</title></head><body><p>" + title + " 的正文。</p></body></html>"
}

type courseJSON struct {
	FolderID       int64  `json:"folder_id"`
	CourseFolderID int64  `json:"course_folder_id"`
	Name           string `json:"name"`
	CourseName     string `json:"course_name"`
	Mission        string `json:"mission"`
	Notes          string `json:"notes"`
	NotesBy        string `json:"notes_by"`
	UpdatedAt      int64  `json:"updated_at"`
	LastViewed     *struct {
		PageID   string `json:"page_id"`
		FolderID int64  `json:"folder_id"`
		Filename string `json:"filename"`
		Title    string `json:"title"`
		ViewedAt int64  `json:"viewed_at"`
	} `json:"last_viewed"`
	Records []struct {
		ID        int64  `json:"id"`
		Author    string `json:"author"`
		Body      string `json:"body"`
		CreatedAt int64  `json:"created_at"`
	} `json:"records"`
	RecordCount int `json:"record_count"`
}

func (e *testEnv) getCourse(folderID int64) *courseJSON {
	e.t.Helper()
	resp := e.request(http.MethodGet, "/admin/api/courses/"+strconv.FormatInt(folderID, 10), nil, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("get course = %d %s", resp.StatusCode, readAll(e.t, resp))
	}
	var out courseJSON
	decode(e.t, resp, &out)
	return &out
}

func (e *testEnv) putCourse(folderID int64, mission, notes string) *http.Response {
	e.t.Helper()
	raw, err := json.Marshal(map[string]string{"mission": mission, "notes": notes})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.request(http.MethodPut, "/admin/api/courses/"+strconv.FormatInt(folderID, 10),
		strings.NewReader(string(raw)), map[string]string{"Content-Type": "application/json"})
}

func TestCourseMissionAndInheritance(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")
	childID := e.createFolder("第1章") // 先建在根下，稍后移动到课程根下
	// 把 childID 挂到 courseID 下
	if resp := e.request(http.MethodPatch, "/admin/api/folders/"+strconv.FormatInt(childID, 10),
		strings.NewReader(`{"parent_id":`+strconv.FormatInt(courseID, 10)+`}`),
		map[string]string{"Content-Type": "application/json"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("move child = %d %s", resp.StatusCode, readAll(t, resp))
	}
	e.uploadLesson(childID, "01-intro.html", quizHTML)

	// 没写 MISSION 之前：这个目录本身就是「隐式课程」，面板能开、MISSION 为空。
	// 这样不必先去后台点一次「设为课程」，每份课件都有地方写目标和记录。
	if got := e.getCourse(courseID); got.CourseFolderID != courseID || got.Mission != "" {
		t.Fatalf("course before mission = %+v, want implicit course with empty mission", got)
	}
	var ctx pageContextWithCourse
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": childID, "filename": "01-intro.html"}), &ctx)
	if ctx.Course == nil || ctx.Course.FolderID != courseID || ctx.Course.Mission != "" {
		t.Fatalf("page context course = %+v, want implicit course", ctx.Course)
	}

	// 写 MISSION 后成为课程根。
	if resp := e.putCourse(courseID, "把数据结构补到能闭卷写出来的程度", "教材：严蔚敏"); resp.StatusCode != http.StatusOK {
		t.Fatalf("put course = %d %s", resp.StatusCode, readAll(t, resp))
	}
	got := e.getCourse(courseID)
	if got.CourseFolderID != courseID || got.Mission == "" || got.Notes != "教材：严蔚敏" || got.NotesBy != "human" {
		t.Fatalf("course after mission = %+v", got)
	}

	// 子目录继承课程根：GET 子目录返回的是课程根的状态。
	sub := e.getCourse(childID)
	if sub.CourseFolderID != courseID || sub.CourseName != "数构" || sub.Mission != got.Mission {
		t.Fatalf("child course view = %+v", sub)
	}

	// 打开子目录下的课件，课件页能看到所属课程（FR-6 验收 1）。
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": childID, "filename": "01-intro.html"}), &ctx)
	if ctx.Course == nil || ctx.Course.FolderID != courseID || ctx.Course.Name != "数构" || ctx.Course.Mission == "" {
		t.Fatalf("page context course = %+v", ctx.Course)
	}

	// v1 不允许课程根嵌套（REQUIREMENTS §12）。
	if resp := e.putCourse(childID, "我也要当课程根", ""); resp.StatusCode != http.StatusConflict {
		t.Fatalf("nested course root = %d, want 409", resp.StatusCode)
	}

	// 顶层普通目录也是隐式课程：面板能开，但没有 MISSION、没有记录。
	otherID := e.createFolder("杂项")
	if o := e.getCourse(otherID); o.CourseFolderID != otherID || o.Mission != "" || len(o.Records) != 0 {
		t.Fatalf("implicit course folder = %+v", o)
	}
}

type pageContextWithCourse struct {
	Mistakes int `json:"mistakes"`
	Course   *struct {
		FolderID int64  `json:"folder_id"`
		Name     string `json:"name"`
		Mission  string `json:"mission"`
	} `json:"course"`
	LastViewed *struct {
		PageID   string `json:"page_id"`
		Filename string `json:"filename"`
	} `json:"last_viewed"`
}

func TestCourseValidation(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")

	cases := []struct {
		name    string
		mission string
		notes   string
		want    int
	}{
		{"MISSION 超长", strings.Repeat("课", 2001), "", http.StatusBadRequest},
		{"说明超长", "", strings.Repeat("说", 8001), http.StatusBadRequest},
		{"正常", "目标", "说明", http.StatusOK},
	}
	for _, c := range cases {
		if resp := e.putCourse(courseID, c.mission, c.notes); resp.StatusCode != c.want {
			t.Fatalf("%s = %d, want %d (%s)", c.name, resp.StatusCode, c.want, readAll(t, resp))
		}
	}

	// 不存在的目录
	if resp := e.putCourse(9999, "x", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("put missing = %d, want 404", resp.StatusCode)
	}
	if resp := e.request(http.MethodGet, "/admin/api/courses/abc", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get bad id = %d, want 404", resp.StatusCode)
	}
	// 未登录
	raw, _ := json.Marshal(map[string]string{"mission": "x"})
	if resp, err := http.Post(e.base+"/admin/api/courses/"+strconv.FormatInt(courseID, 10), "application/json", strings.NewReader(string(raw))); err == nil {
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon put course = %d, want 401", resp.StatusCode)
		}
	} else {
		t.Fatal(err)
	}
}

func TestLearningRecordsAppendOnly(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")
	childID := e.createFolder("第1章")
	e.request(http.MethodPatch, "/admin/api/folders/"+strconv.FormatInt(childID, 10),
		strings.NewReader(`{"parent_id":`+strconv.FormatInt(courseID, 10)+`}`),
		map[string]string{"Content-Type": "application/json"})

	// 没有课程根时记录无处可挂。
	if resp := e.postJSON("/admin/api/courses/"+strconv.FormatInt(courseID, 10)+"/records",
		map[string]any{"body": "还不属于任何课程"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("record without course root = %d, want 400", resp.StatusCode)
	}

	e.putCourse(courseID, "把数据结构补到能闭卷写出来", "")

	// 空内容和超长都拒。
	for _, c := range []struct {
		body string
		want int
	}{
		{"", http.StatusBadRequest},
		{"   ", http.StatusBadRequest},
		{strings.Repeat("记", 8001), http.StatusBadRequest},
	} {
		if resp := e.postJSON("/admin/api/courses/"+strconv.FormatInt(courseID, 10)+"/records",
			map[string]any{"body": c.body}); resp.StatusCode != c.want {
			t.Fatalf("record %q = %d, want %d", c.body[:min(len(c.body), 12)], resp.StatusCode, c.want)
		}
	}

	// 从子目录提交，记录挂在课程根上（FR-8）。
	resp := e.postJSON("/admin/api/courses/"+strconv.FormatInt(childID, 10)+"/records",
		map[string]any{"body": "今天学完 2.3，窗口那块没懂"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add record = %d %s", resp.StatusCode, readAll(t, resp))
	}
	var rec struct {
		ID        int64  `json:"id"`
		Author    string `json:"author"`
		Body      string `json:"body"`
		CreatedAt int64  `json:"created_at"`
	}
	decode(t, resp, &rec)
	if rec.Author != "human" || rec.ID == 0 || rec.Body == "" {
		t.Fatalf("record = %+v", rec)
	}

	got := e.getCourse(courseID)
	if len(got.Records) != 1 || got.Records[0].Author != "human" {
		t.Fatalf("records = %+v", got.Records)
	}
	if got.RecordCount != 1 {
		t.Fatalf("record_count = %d, want 1", got.RecordCount)
	}

	// 只追加：没有改/删路由。
	for _, c := range []struct {
		method string
		path   string
	}{
		{http.MethodPatch, "/admin/api/courses/" + strconv.FormatInt(courseID, 10) + "/records/" + strconv.FormatInt(rec.ID, 10)},
		{http.MethodDelete, "/admin/api/courses/" + strconv.FormatInt(courseID, 10) + "/records/" + strconv.FormatInt(rec.ID, 10)},
	} {
		if r := e.request(c.method, c.path, strings.NewReader(`{"body":"改一下"}`), map[string]string{"Content-Type": "application/json"}); r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 404/405", c.method, c.path, r.StatusCode)
		}
	}
	if len(e.getCourse(courseID).Records) != 1 {
		t.Fatal("record changed or deleted: append-only violated")
	}
}

func TestLearningRecordsOrderAndLimit(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")
	e.putCourse(courseID, "目标", "")

	for i := 1; i <= 25; i++ {
		body := "记录 " + strconv.Itoa(i)
		resp := e.postJSON("/admin/api/courses/"+strconv.FormatInt(courseID, 10)+"/records", map[string]any{"body": body})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("add %d = %d", i, resp.StatusCode)
		}
	}

	got := e.getCourse(courseID)
	if len(got.Records) != 20 {
		t.Fatalf("records = %d, want 20 (默认最近 20 条)", len(got.Records))
	}
	if got.RecordCount != 25 {
		t.Fatalf("record_count = %d, want 25（总数不能被截断成 20）", got.RecordCount)
	}
	if got.Records[0].Body != "记录 25" {
		t.Fatalf("first record = %q, want newest first", got.Records[0].Body)
	}
}

func TestCourseLastViewed(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")
	e.putCourse(courseID, "目标", "")
	fileA := "01-a.html"
	fileB := "02-b.html"
	e.uploadLesson(courseID, fileA, lessonWithTitle("第 1 课 · 绪论"))
	e.uploadLesson(courseID, fileB, lessonWithTitle("第 2 课 · 线性表"))

	// 一开始没有任何打开记录。
	if got := e.getCourse(courseID); got.LastViewed != nil {
		t.Fatalf("last_viewed = %+v, want nil", got.LastViewed)
	}

	// 打开 A（模拟设备 A）。
	if resp := e.postJSON("/admin/api/page-context", map[string]any{"folder_id": courseID, "filename": fileA}); resp.StatusCode != http.StatusOK {
		t.Fatalf("page-context A = %d", resp.StatusCode)
	}
	if got := e.getCourse(courseID); got.LastViewed == nil || got.LastViewed.Filename != fileA {
		t.Fatalf("last_viewed after A = %+v", got.LastViewed)
	}

	// 在「另一台设备」上打开 B：此时「上次学到」应该还是 A。
	// 每次都解到新变量里：字段被省略时复用结构体会残留上一次的值。
	var openB pageContextWithCourse
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": courseID, "filename": fileB}), &openB)
	if openB.LastViewed == nil || openB.LastViewed.Filename != fileA {
		t.Fatalf("page B last_viewed = %+v, want previous lesson A", openB.LastViewed)
	}

	// 再次打开 B：上次就是当前页，不该再提示。
	var againB pageContextWithCourse
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": courseID, "filename": fileB}), &againB)
	if againB.LastViewed != nil {
		t.Fatalf("same-page last_viewed = %+v, want nil", againB.LastViewed)
	}

	// 同一天重复打开只留一条（FR-9 验收 2）。
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM page_views`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("page_views = %d, want 2（一天一课一条）", n)
	}
}

func TestCourseNotesFromChildFolderLandOnRoot(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")
	childID := e.createFolder("第1章")
	e.request(http.MethodPatch, "/admin/api/folders/"+itoa(childID),
		strings.NewReader(`{"parent_id":`+itoa(courseID)+`}`),
		map[string]string{"Content-Type": "application/json"})
	e.putCourse(courseID, "目标", "旧说明")

	// 在子目录上只改说明：应落到课程根，而不是在那个子目录上留一条孤儿记录。
	if resp := e.putCourse(childID, "", "从子目录改的说明"); resp.StatusCode != http.StatusOK {
		t.Fatalf("put notes on child = %d %s", resp.StatusCode, readAll(t, resp))
	}
	if got := e.getCourse(courseID); got.Notes != "从子目录改的说明" {
		t.Fatalf("root notes = %q, want updated", got.Notes)
	}
	var rows int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM course_meta`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("course_meta rows = %d, want 1（子目录不该有独立记录）", rows)
	}

	// 记录写到不存在的目录：404 而不是「不是课程根」。
	if resp := e.postJSON("/admin/api/courses/9999/records", map[string]any{"body": "x"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("record on missing folder = %d, want 404", resp.StatusCode)
	}

	// 清空 MISSION 后不再是课程根：退回隐式课程（顶层目录本身），子目录跟随它。
	if resp := e.putCourse(courseID, "", "还在的说明"); resp.StatusCode != http.StatusOK {
		t.Fatalf("clear mission = %d", resp.StatusCode)
	}
	if got := e.getCourse(courseID); got.CourseFolderID != courseID || got.Mission != "" {
		t.Fatalf("after clearing mission = %+v, want implicit course", got)
	}
	if got := e.getCourse(childID); got.CourseFolderID != courseID {
		t.Fatalf("child after clearing mission = %+v, want implicit top-level course", got)
	}
}

func TestFolderDeleteReportsLearningRecords(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	courseID := e.createFolder("数构")
	childID := e.createFolder("第1章")
	e.request(http.MethodPatch, "/admin/api/folders/"+strconv.FormatInt(childID, 10),
		strings.NewReader(`{"parent_id":`+strconv.FormatInt(courseID, 10)+`}`),
		map[string]string{"Content-Type": "application/json"})
	e.putCourse(courseID, "目标", "")
	for _, body := range []string{"根上的一条", "子目录的一条"} {
		if resp := e.postJSON("/admin/api/courses/"+strconv.FormatInt(childID, 10)+"/records", map[string]any{"body": body}); resp.StatusCode != http.StatusCreated {
			t.Fatalf("add record = %d", resp.StatusCode)
		}
	}

	// 树的 record_count 是子树累计：删除确认要用它显示「将同时删除 N 条」。
	resp := e.request(http.MethodGet, "/admin/api/tree", nil, nil)
	var tree struct {
		Folders []struct {
			ID          int64 `json:"id"`
			RecordCount int   `json:"record_count"`
		} `json:"folders"`
	}
	decode(t, resp, &tree)
	found := false
	for _, f := range tree.Folders {
		if f.ID == courseID {
			found = true
			if f.RecordCount != 2 {
				t.Fatalf("record_count = %d, want 2", f.RecordCount)
			}
		}
	}
	if !found {
		t.Fatal("course folder missing from tree")
	}

	resp = e.request(http.MethodDelete, "/admin/api/folders/"+strconv.FormatInt(courseID, 10)+"?recursive=1", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete folder = %d %s", resp.StatusCode, readAll(t, resp))
	}
	var del struct {
		Folders int `json:"deleted_folders"`
		Pages   int `json:"deleted_pages"`
		Records int `json:"deleted_records"`
	}
	decode(t, resp, &del)
	if del.Records != 2 {
		t.Fatalf("deleted_records = %+d, want 2 (%+v)", del.Records, del)
	}
	var n int
	if err := e.store.DB.QueryRow(`SELECT COUNT(*) FROM learning_records`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("learning_records left = %d, want 0", n)
	}
}

// 个人页用的一次性课程列表：课程卡片 + 上次学到 + 最近一条记录。
func TestCourseListForPersonalPage(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	a := e.createFolder("数据结构")
	b := e.createFolder("计算机网络")
	e.putCourse(a, "补到能闭卷写出来", "教材：严蔚敏")
	e.putCourse(b, "把 TCP 啃下来", "")
	e.uploadLesson(a, "01.html", lessonWithTitle("第 1 课"))
	if resp := e.postJSON("/admin/api/courses/"+itoa(a)+"/records", map[string]any{"body": "今天学完绪论"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("record = %d", resp.StatusCode)
	}
	if resp := e.postJSON("/admin/api/page-context", map[string]any{"folder_id": a, "filename": "01.html"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("page-context = %d", resp.StatusCode)
	}

	resp := e.request(http.MethodGet, "/admin/api/courses", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("course list = %d", resp.StatusCode)
	}
	var out struct {
		Courses []struct {
			FolderID    int64  `json:"folder_id"`
			Name        string `json:"name"`
			Mission     string `json:"mission"`
			RecordCount int    `json:"record_count"`
			LastViewed  *struct {
				Filename string `json:"filename"`
				Title    string `json:"title"`
			} `json:"last_viewed"`
			LastRecord *struct {
				Author string `json:"author"`
				Body   string `json:"body"`
			} `json:"last_record"`
		} `json:"courses"`
	}
	decode(t, resp, &out)
	if len(out.Courses) != 2 {
		t.Fatalf("courses = %d, want 2", len(out.Courses))
	}
	card := out.Courses[0]
	if card.FolderID != a || card.Name != "数据结构" || card.RecordCount != 1 {
		t.Fatalf("card = %+v", card)
	}
	if card.LastViewed == nil || card.LastViewed.Filename != "01.html" {
		t.Fatalf("last_viewed = %+v", card.LastViewed)
	}
	if card.LastRecord == nil || card.LastRecord.Body != "今天学完绪论" {
		t.Fatalf("last_record = %+v", card.LastRecord)
	}

	// 没登录拿不到：个人页据此显示登录提示。
	if resp, err := http.Get(e.base + "/admin/api/courses"); err == nil {
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon course list = %d, want 401", resp.StatusCode)
		}
	} else {
		t.Fatal(err)
	}
}

// 管理员在外壳里的搜索要能覆盖私有课件；匿名搜索不能。
func TestAdminSearchIncludesPrivate(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	priv := e.createFolder("私有课")
	e.uploadLesson(priv, "01.html", lessonWithTitle("只有登录能看的单链表"))

	resp := e.request(http.MethodGet, "/api/search?q="+url.QueryEscape("单链表"), nil, nil)
	var pub struct {
		Count int `json:"count"`
	}
	decode(t, resp, &pub)
	if pub.Count != 0 {
		t.Fatalf("public search = %d, want 0（私有课件不该出现）", pub.Count)
	}

	resp = e.request(http.MethodGet, "/admin/api/search?q="+url.QueryEscape("单链表"), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin search = %d", resp.StatusCode)
	}
	var admin struct {
		Count int `json:"count"`
	}
	decode(t, resp, &admin)
	if admin.Count != 1 {
		t.Fatalf("admin search = %d, want 1", admin.Count)
	}
}

// 隐式课程：顶层目录就算没 MISSION 也能开面板；写 MISSION 后就变成正式课程根。
func TestImplicitCourseBecomesRoot(t *testing.T) {
	e := newTestEnv(t)
	e.mustLogin()
	top := e.createFolder("数据结构")
	sub := e.createFolder("第1章")
	e.request(http.MethodPatch, "/admin/api/folders/"+itoa(sub),
		strings.NewReader(`{"parent_id":`+itoa(top)+`}`),
		map[string]string{"Content-Type": "application/json"})
	e.uploadLesson(sub, "01.html", lessonWithTitle("第 1 课"))

	// 还没 MISSION：课件页也能拿到课程（隐式 = 顶层目录），但 mission 为空。
	var ctx pageContextWithCourse
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": sub, "filename": "01.html"}), &ctx)
	if ctx.Course == nil || ctx.Course.FolderID != top || ctx.Course.Mission != "" {
		t.Fatalf("implicit course = %+v, want top-level folder with empty mission", ctx.Course)
	}

	// 在面板里写 MISSION：同一个目录变成正式课程根，AI 才读得到。
	if resp := e.putCourse(top, "补到能闭卷写出来", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("set mission = %d %s", resp.StatusCode, readAll(t, resp))
	}
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": sub, "filename": "01.html"}), &ctx)
	if ctx.Course == nil || ctx.Course.FolderID != top || ctx.Course.Mission != "补到能闭卷写出来" {
		t.Fatalf("after mission = %+v", ctx.Course)
	}

	// 直接放在站点根下的课件不属于任何课程：不显示课程面板。
	e.uploadLesson(1, "root-lesson.html", lessonWithTitle("根上的课件"))
	var rootCtx pageContextWithCourse
	decode(t, e.postJSON("/admin/api/page-context", map[string]any{"folder_id": 1, "filename": "root-lesson.html"}), &rootCtx)
	if rootCtx.Course != nil {
		t.Fatalf("root-level lesson course = %+v, want nil", rootCtx.Course)
	}
}
