package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"homelab-teach/internal/db"
)

const (
	// 上限按「2000 字题干 + 8 项 ×500 字选项」的最坏情况留出余量：
	// 中文按 UTF-8 3 字节算约 18KB，8KB 装不下，会把合法上报直接 413 掉。
	// 只有管理员会话能写这条路径，且有 120/分钟限流，32KB 足够安全。
	maxQuizBodyBytes = 32 << 10
	// 单条上报的内容上限：题干 2000 字、选项 8 项 × 500 字、所选答案 200 字。
	maxQuestionRunes = 2000
	maxOptionRunes   = 500
	maxOptions       = 8
	maxAnswerRunes   = 200
)

// qid 由客户端按题干算 FNV-1a 得到，服务端只校验形状，不重算。
var qidPattern = regexp.MustCompile(`^[0-9a-f]{1,64}$`)

type quizReport struct {
	FolderID    int64    `json:"folder_id"`
	Filename    string   `json:"filename"`
	QID         string   `json:"qid"`
	Correct     bool     `json:"correct"`
	Answer      string   `json:"answer"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	AnswerIndex int      `json:"answer_index"`
}

type pageRef struct {
	FolderID int64  `json:"folder_id"`
	Filename string `json:"filename"`
}

type mistakeResponse struct {
	QID         string   `json:"qid"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	AnswerIndex int      `json:"answer_index"`
	LastAnswer  string   `json:"last_answer"`
	Wrongs      int      `json:"wrongs"`
	LastAt      int64    `json:"last_at"`
}

type pageContextResponse struct {
	Mistakes int               `json:"mistakes"`
	Items    []mistakeResponse `json:"items"`
	// 课程信息只在管理员会话下返回：课程名/MISSION 给工具栏，上次学到哪给续读。
	Course     *courseBrief    `json:"course,omitempty"`
	LastViewed *lastViewedView `json:"last_viewed,omitempty"`
}

// decodeSmallJSON 与 decodeJSON 同样的「只能一个对象」规则，
// 但把请求体限制在 32KB：够装下最长题干与选项，又不至于任人上传大文件。
func decodeSmallJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxQuizBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("请求体只能包含一个 JSON 对象")
	}
	return nil
}

// handleQuizReport 记录一次答题。身份来自管理会话（requireAdmin 已校验），
// 课件身份由 folder_id + filename 反查，不信客户端传 page_id。
func (s *Server) handleQuizReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sess := SessionFrom(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	if ok, retry := s.quizLimiter.allow(sess.ID); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "太频繁了")
		return
	}

	var in quizReport
	if err := decodeSmallJSON(w, r, &in); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "单次上报不能超过 32KB")
			return
		}
		writeErr(w, http.StatusBadRequest, "bad_request", "JSON 格式错误")
		return
	}
	if msg, ok := validateQuizReport(&in); !ok {
		writeErr(w, http.StatusBadRequest, "bad_request", msg)
		return
	}

	ctx := r.Context()
	page, err := s.store.PageByFolderFilename(ctx, s.store.DB, in.FolderID, in.Filename)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not_found", "课件不存在")
		return
	}
	if err != nil {
		s.internal(w, "读取课件失败", err)
		return
	}

	if err := s.store.InsertQuizAttempt(ctx, s.store.DB, &db.QuizAttempt{
		PageID:      page.ID,
		QID:         in.QID,
		Correct:     in.Correct,
		Answer:      in.Answer,
		Question:    in.Question,
		Options:     in.Options,
		AnswerIndex: in.AnswerIndex,
		IP:          clientIP(r),
		CreatedAt:   time.Now().Unix(),
	}); err != nil {
		s.internal(w, "写入答题记录失败", err)
		return
	}
	writeNoContent(w)
}

func validateQuizReport(in *quizReport) (string, bool) {
	if in.FolderID <= 0 {
		return "folder_id 必须是正整数", false
	}
	if !validFilename(in.Filename) {
		return "filename 非法", false
	}
	if !qidPattern.MatchString(in.QID) {
		return "qid 必须是 1–64 位小写十六进制", false
	}
	if utf8.RuneCountInString(in.Answer) > maxAnswerRunes {
		return "answer 过长", false
	}
	if utf8.RuneCountInString(in.Question) > maxQuestionRunes {
		return "question 过长", false
	}
	if len(in.Options) > maxOptions {
		return "options 最多 8 项", false
	}
	for _, opt := range in.Options {
		if utf8.RuneCountInString(opt) > maxOptionRunes {
			return "options 单项过长", false
		}
	}
	// -1 表示「未知」，允许；没有选项字段的稀疏上报也允许（零值 0 不能因此被拒），
	// 只有真的给了选项却指向不存在的下标才算错。
	if in.AnswerIndex < -1 {
		return "answer_index 越界", false
	}
	if len(in.Options) > 0 && in.AnswerIndex >= len(in.Options) {
		return "answer_index 越界", false
	}
	return "", true
}

// handlePageContext 在打开课件时调用：记一次打开（按天去重），
// 并返回本课的待重做错题摘要。
func (s *Server) handlePageContext(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var in pageRef
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "JSON 格式错误")
		return
	}
	if in.FolderID <= 0 || !validFilename(in.Filename) {
		writeErr(w, http.StatusBadRequest, "bad_request", "folder_id 或 filename 非法")
		return
	}

	ctx := r.Context()
	page, err := s.store.PageByFolderFilename(ctx, s.store.DB, in.FolderID, in.Filename)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not_found", "课件不存在或不可见")
		return
	}
	if err != nil {
		s.internal(w, "读取课件失败", err)
		return
	}

	// 先取「上次学到哪」再记这次打开，否则拿到的永远是当前这一页。
	course, lastViewed := s.pageCourseContext(ctx, page.FolderID)
	if lastViewed != nil && lastViewed.PageID == page.ID {
		lastViewed = nil
	}

	now := time.Now()
	if err := s.store.TouchPageView(ctx, s.store.DB, page.ID, now.Format("2006-01-02"), now.Unix()); err != nil {
		// 打开记录写失败不该挡住看课件，记日志继续。
		s.log.Error("写入打开记录失败", "err", err, "page", page.ID)
	}

	items, err := s.store.MistakesForPage(ctx, s.store.DB, page.ID)
	if err != nil {
		s.internal(w, "读取错题失败", err)
		return
	}

	out := pageContextResponse{
		Mistakes:   len(items),
		Items:      make([]mistakeResponse, 0, len(items)),
		Course:     course,
		LastViewed: lastViewed,
	}
	for _, it := range items {
		opts := it.Options
		if opts == nil {
			opts = []string{}
		}
		out.Items = append(out.Items, mistakeResponse{
			QID:         it.QID,
			Question:    it.Question,
			Options:     opts,
			AnswerIndex: it.AnswerIndex,
			LastAnswer:  it.LastAnswer,
			Wrongs:      it.Wrongs,
			LastAt:      it.LastAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}
