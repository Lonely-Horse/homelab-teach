package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"homelab-teach/internal/db"
)

const (
	maxMissionRunes = 2000
	maxNotesRunes   = 8000
	maxRecordRunes  = 8000
	// PUT 的 body 要装得下 2000 字 MISSION + 8000 字说明（中文 UTF-8 约 30KB）。
	maxCourseBodyBytes = 64 << 10
	// 后台课程页默认返回最近 20 条，MCP 也是这个默认值。
	courseRecordLimit = 20
)

type learningRecordView struct {
	ID        int64  `json:"id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

type lastViewedView struct {
	PageID   string `json:"page_id"`
	FolderID int64  `json:"folder_id"`
	Filename string `json:"filename"`
	Title    string `json:"title"`
	ViewedAt int64  `json:"viewed_at"`
}

// courseBrief 是给课件页看的课程摘要：只带能显示的东西，不带记录列表。
type courseBrief struct {
	FolderID int64  `json:"folder_id"`
	Name     string `json:"name"`
	Mission  string `json:"mission"`
}

type courseResponse struct {
	FolderID       int64                `json:"folder_id"`
	CourseFolderID int64                `json:"course_folder_id"`
	Name           string               `json:"name"`
	CourseName     string               `json:"course_name"`
	Mission        string               `json:"mission"`
	Notes          string               `json:"notes"`
	NotesBy        string               `json:"notes_by"`
	UpdatedAt      int64                `json:"updated_at"`
	LastViewed     *lastViewedView      `json:"last_viewed"`
	Records        []learningRecordView `json:"records"`
	// RecordCount 是课程根上的记录总数；Records 只带最近 20 条，
	// 前端不能拿 len(Records) 当总数显示。
	RecordCount int `json:"record_count"`
}

// implicitCourse 找「默认属于哪门课」：没有 MISSION 时，把最上层的普通目录当课程。
// 这样每份课件都有课程面板可写，不必先去后台点一次「设为课程」。
func (s *Server) implicitCourse(ctx context.Context, folderID int64) (*db.Folder, error) {
	cur := folderID
	for depth := 0; depth < 64; depth++ {
		f, err := s.store.Folder(ctx, s.store.DB, cur)
		if err != nil {
			return nil, err
		}
		// 直接躺在站点根下的课件没有「课程」可言，别把 _root 当课程名。
		if f.ID == 1 {
			return nil, db.ErrNotFound
		}
		if f.ParentID == 1 {
			return f, nil
		}
		cur = f.ParentID
	}
	return nil, db.ErrNotFound
}

// courseFor 先按 MISSION 找课程根；找不到就退回「最上层普通目录」。
func (s *Server) courseFor(ctx context.Context, folderID int64) (*db.Folder, *db.CourseMeta, error) {
	root, meta, err := s.resolveCourse(ctx, folderID)
	if err != nil || root != nil {
		return root, meta, err
	}
	implicit, err := s.implicitCourse(ctx, folderID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	return implicit, nil, nil
}

// resolveCourse 返回 folderID 所属的课程根与课程状态；没有课程根时 meta 为 nil。
// 只读，不改库。
func (s *Server) resolveCourse(ctx context.Context, folderID int64) (*db.Folder, *db.CourseMeta, error) {
	root, err := s.store.CourseRootFor(ctx, s.store.DB, folderID)
	if errors.Is(err, db.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	meta, err := s.store.CourseMeta(ctx, s.store.DB, root.ID)
	if errors.Is(err, db.ErrNotFound) {
		// mission 非空就一定有行；走到这里说明数据不一致，按「没有课程状态」处理。
		return root, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return root, meta, nil
}

func viewRecords(rows []db.LearningRecord) []learningRecordView {
	out := make([]learningRecordView, 0, len(rows))
	for _, r := range rows {
		out = append(out, learningRecordView{
			ID:        r.ID,
			Author:    r.Author,
			Body:      r.Body,
			CreatedAt: r.CreatedAt,
		})
	}
	return out
}

func viewLastOpened(o *db.OpenedPage) *lastViewedView {
	if o == nil {
		return nil
	}
	return &lastViewedView{
		PageID:   o.PageID,
		FolderID: o.FolderID,
		Filename: o.Filename,
		Title:    o.Title,
		ViewedAt: o.ViewedAt,
	}
}

// courseStatus 组装后台课程页的数据。folderID 可以是课程根下的任意目录。
func (s *Server) courseStatus(ctx context.Context, folderID int64) (*courseResponse, error) {
	folder, err := s.store.Folder(ctx, s.store.DB, folderID)
	if err != nil {
		return nil, err
	}

	out := &courseResponse{
		FolderID: folderID,
		Name:     folder.Name,
		Records:  []learningRecordView{},
	}

	viewFolderID := folderID
	root, meta, err := s.courseFor(ctx, folderID)
	if err != nil {
		return nil, err
	}
	if root != nil && meta != nil {
		out.CourseFolderID = root.ID
		out.CourseName = root.Name
		out.Mission = meta.Mission
		out.Notes = meta.Notes
		out.NotesBy = meta.NotesBy
		out.UpdatedAt = meta.UpdatedAt
		viewFolderID = root.ID

		records, err := s.store.LearningRecords(ctx, s.store.DB, root.ID, courseRecordLimit)
		if err != nil {
			return nil, err
		}
		out.Records = viewRecords(records)
		out.RecordCount, err = s.store.LearningRecordCount(ctx, s.store.DB, root.ID)
		if err != nil {
			return nil, err
		}
	} else if root != nil {
		// 隐式课程：还没有 MISSION，但面板照样能打开（写一句就成课程根）。
		out.CourseFolderID = root.ID
		out.CourseName = root.Name
		viewFolderID = root.ID
	}
	// 打开记录只在后台展示（需求 §7：AI 不可读）。
	opened, err := s.store.LastOpenedInSubtree(ctx, s.store.DB, viewFolderID)
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		return nil, err
	}
	out.LastViewed = viewLastOpened(opened)

	return out, nil
}

type courseCard struct {
	FolderID    int64               `json:"folder_id"`
	Name        string              `json:"name"`
	Mission     string              `json:"mission"`
	Notes       string              `json:"notes"`
	NotesBy     string              `json:"notes_by"`
	UpdatedAt   int64               `json:"updated_at"`
	LastViewed  *lastViewedView     `json:"last_viewed"`
	RecordCount int                 `json:"record_count"`
	LastRecord  *learningRecordView `json:"last_record"`
}

// handleListCourses 给个人页一次性列出所有课程根。
// 只给已登录的管理员看：需求 §7 里 MISSION 只对管理员和 AI 可见。
func (s *Server) handleListCourses(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	metas, err := s.store.CourseRoots(ctx, s.store.DB)
	if err != nil {
		s.internal(w, "读取课程列表失败", err)
		return
	}
	folders, err := s.store.Folders(ctx, s.store.DB)
	if err != nil {
		s.internal(w, "读取文件夹失败", err)
		return
	}
	byID := make(map[int64]db.Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	counts, err := s.store.LearningRecordCounts(ctx, s.store.DB)
	if err != nil {
		s.internal(w, "统计学习记录失败", err)
		return
	}

	out := make([]courseCard, 0, len(metas))
	for _, m := range metas {
		f, ok := byID[m.FolderID]
		if !ok {
			continue
		}
		card := courseCard{
			FolderID:    m.FolderID,
			Name:        f.Name,
			Mission:     m.Mission,
			Notes:       m.Notes,
			NotesBy:     m.NotesBy,
			UpdatedAt:   m.UpdatedAt,
			RecordCount: counts[m.FolderID],
		}
		if opened, err := s.store.LastOpenedInSubtree(ctx, s.store.DB, m.FolderID); err == nil {
			card.LastViewed = viewLastOpened(opened)
		} else if !errors.Is(err, db.ErrNotFound) {
			s.internal(w, "读取上次打开记录失败", err)
			return
		}
		if rec, err := s.store.LatestLearningRecord(ctx, s.store.DB, m.FolderID); err == nil {
			views := viewRecords([]db.LearningRecord{*rec})
			card.LastRecord = &views[0]
		} else if !errors.Is(err, db.ErrNotFound) {
			s.internal(w, "读取最近学习记录失败", err)
			return
		}
		out = append(out, card)
	}
	writeJSON(w, http.StatusOK, map[string]any{"courses": out})
}

func (s *Server) handleGetCourse(w http.ResponseWriter, r *http.Request, folderID int64) {
	out, err := s.courseStatus(r.Context(), folderID)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "folder_not_found", "文件夹不存在")
		return
	}
	if err != nil {
		s.internal(w, "读取课程状态失败", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutCourse(w http.ResponseWriter, r *http.Request, folderID int64) {
	r.Body = http.MaxBytesReader(w, r.Body, maxCourseBodyBytes)
	var req struct {
		Mission string `json:"mission"`
		Notes   string `json:"notes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "JSON 格式错误")
		return
	}
	mission := strings.TrimSpace(req.Mission)
	notes := strings.TrimSpace(req.Notes)
	if utf8.RuneCountInString(mission) > maxMissionRunes {
		writeErr(w, http.StatusBadRequest, "bad_request", "MISSION 不能超过 2000 字")
		return
	}
	if utf8.RuneCountInString(notes) > maxNotesRunes {
		writeErr(w, http.StatusBadRequest, "bad_request", "说明不能超过 8000 字")
		return
	}

	ctx := r.Context()
	if _, err := s.store.Folder(ctx, s.store.DB, folderID); errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "folder_not_found", "文件夹不存在")
		return
	} else if err != nil {
		s.internal(w, "读取文件夹失败", err)
		return
	}

	// v1 不允许课程根嵌套：祖先已经是课程根时，这里再写 MISSION 会产生两门课的子树。
	if mission != "" {
		nested, err := s.store.HasCourseRootAncestor(ctx, s.store.DB, folderID)
		if err != nil {
			s.internal(w, "检查课程根失败", err)
			return
		}
		if nested {
			writeErr(w, http.StatusConflict, "nested_course_root", "上级目录已经是课程根，v1 不支持课程根嵌套")
			return
		}
	}

	// 只改说明时写到课程根上：子目录的说明不是独立的，写在自己身上会让
	// 后台显示的是父级说明、改的却是另一行。
	target := folderID
	saveMission := mission
	if mission == "" {
		root, meta, err := s.resolveCourse(ctx, folderID)
		if err != nil {
			s.internal(w, "读取课程根失败", err)
			return
		}
		if root != nil {
			target = root.ID
			// 目标是祖先课程根时，这次请求只改说明，MISSION 必须原样保留。
			if root.ID != folderID && meta != nil {
				saveMission = meta.Mission
			}
		}
	}

	now := time.Now().Unix()
	if err := s.store.SaveCourseMeta(ctx, s.store.DB, target, saveMission, notes, now); err != nil {
		s.internal(w, "保存课程状态失败", err)
		return
	}
	s.log.Info("保存课程状态", "folder_id", target, "requested", folderID, "is_course_root", mission != "", "ip", clientIP(r))

	out, err := s.courseStatus(ctx, folderID)
	if err != nil {
		s.internal(w, "读取课程状态失败", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAddLearningRecord(w http.ResponseWriter, r *http.Request, folderID int64) {
	var req struct {
		Body string `json:"body"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "JSON 格式错误")
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "记录内容不能为空")
		return
	}
	if utf8.RuneCountInString(body) > maxRecordRunes {
		writeErr(w, http.StatusBadRequest, "bad_request", "记录不能超过 8000 字")
		return
	}

	ctx := r.Context()
	if _, err := s.store.Folder(ctx, s.store.DB, folderID); errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "folder_not_found", "文件夹不存在")
		return
	} else if err != nil {
		s.internal(w, "读取文件夹失败", err)
		return
	}

	root, _, err := s.resolveCourse(ctx, folderID)
	if err != nil {
		s.internal(w, "读取课程根失败", err)
		return
	}
	if root == nil {
		// 还没有 MISSION 就没有课程根，记录无处可挂。
		writeErr(w, http.StatusBadRequest, "not_a_course_root", "该目录还不属于任何课程：先给课程根写 MISSION")
		return
	}

	now := time.Now().Unix()
	id, err := s.store.InsertLearningRecord(ctx, s.store.DB, root.ID, db.AuthorHuman, body, now)
	if err != nil {
		s.internal(w, "写入学习记录失败", err)
		return
	}
	s.log.Info("追加学习记录", "folder_id", root.ID, "id", id, "author", db.AuthorHuman, "ip", clientIP(r))
	writeJSON(w, http.StatusCreated, learningRecordView{
		ID:        id,
		Author:    db.AuthorHuman,
		Body:      body,
		CreatedAt: now,
	})
}

// pageCourseContext 是课件页需要的课程信息：所属课程 + 上次学到哪。
// 打开记录按需求 §7 只给管理员看，所以只出现在这条后台接口里。
func (s *Server) pageCourseContext(ctx context.Context, folderID int64) (*courseBrief, *lastViewedView) {
	root, meta, err := s.courseFor(ctx, folderID)
	if err != nil {
		s.log.Error("读取所属课程失败", "err", err, "folder_id", folderID)
		return nil, nil
	}

	var brief *courseBrief
	viewFolderID := folderID
	if root != nil {
		brief = &courseBrief{FolderID: root.ID, Name: root.Name}
		if meta != nil {
			brief.Mission = meta.Mission
		}
		viewFolderID = root.ID
	}

	opened, err := s.store.LastOpenedInSubtree(ctx, s.store.DB, viewFolderID)
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		s.log.Error("读取上次打开记录失败", "err", err, "folder_id", viewFolderID)
		return brief, nil
	}
	return brief, viewLastOpened(opened)
}
