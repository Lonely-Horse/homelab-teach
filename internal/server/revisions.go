package server

import (
	"errors"
	"net/http"
	"time"

	"homelab-teach/internal/content"
	"homelab-teach/internal/db"
)

type revisionView struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

func (s *Server) handleListRevisions(w http.ResponseWriter, r *http.Request, pageID string) {
	ctx := r.Context()
	page, err := s.store.PageByID(ctx, s.store.DB, pageID)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "page_not_found", "课件不存在")
		return
	}
	if err != nil {
		s.internal(w, "读取课件失败", err)
		return
	}

	revs, err := s.store.Revisions(ctx, s.store.DB, page.ID, 20)
	if err != nil {
		s.internal(w, "读取版本列表失败", err)
		return
	}
	items := make([]revisionView, 0, len(revs))
	for _, rev := range revs {
		items = append(items, revisionView{ID: rev.ID, Title: rev.Title, Size: rev.Size, CreatedAt: rev.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"page_id": page.ID,
		"title":   page.Title,
		"items":   items,
	})
}

// handleRestoreRevision 回滚到某一版。回滚本身也会把当前内容存成一版，
// 所以「回滚的回滚」是可能的。
func (s *Server) handleRestoreRevision(w http.ResponseWriter, r *http.Request, pageID string, revID int64) {
	ctx := r.Context()
	page, err := s.store.PageByID(ctx, s.store.DB, pageID)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "page_not_found", "课件不存在")
		return
	}
	if err != nil {
		s.internal(w, "读取课件失败", err)
		return
	}

	rev, html, err := s.store.RevisionWithHTML(ctx, s.store.DB, page.ID, revID)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "revision_not_found", "版本不存在")
		return
	}
	if err != nil {
		s.internal(w, "读取版本内容失败", err)
		return
	}

	now := time.Now().Unix()
	if err := s.store.SnapshotPage(ctx, s.store.DB, page.ID, now); err != nil {
		s.internal(w, "保存当前版本失败", err)
		return
	}
	// body_text 不存版本里：回滚时按同一套规则重新提取，保证和上传时一致。
	if err := s.store.UpdatePageContent(ctx, s.store.DB, page.ID, rev.Title, html,
		content.BodyText(html), rev.Size, rev.SHA256, page.Source, now); err != nil {
		s.internal(w, "写入回滚内容失败", err)
		return
	}
	if _, err := s.store.TrimRevisions(ctx, s.store.DB, page.ID, maxRevisionsPerPage); err != nil {
		s.internal(w, "修剪版本失败", err)
		return
	}

	s.log.Info("回滚课件", "page_id", page.ID, "revision_id", rev.ID, "ip", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"page_id":     page.ID,
		"filename":    page.Filename,
		"title":       rev.Title,
		"revision_id": rev.ID,
		"restored_at": now,
	})
}
