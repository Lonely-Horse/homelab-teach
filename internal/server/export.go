package server

import (
	"net/http"
	"time"

	"homelab-teach/internal/db"
)

type exportPayload struct {
	Version    int   `json:"version"`
	ExportedAt int64 `json:"exported_at"`
	*db.Export
}

// handleExport 导出一份 JSON：课程状态、学习记录、答题记录、课件元数据。
// 不含课件 HTML（能重新生成），也不含答题 IP（不是学习数据）。
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := s.store.ExportAll(r.Context(), s.store.DB)
	if err != nil {
		s.internal(w, "导出失败", err)
		return
	}
	now := time.Now()
	w.Header().Set("Content-Disposition",
		`attachment; filename="homelab-teach-export-`+now.Format("2006-01-02")+`.json"`)
	writeJSON(w, http.StatusOK, exportPayload{Version: 1, ExportedAt: now.Unix(), Export: data})
	s.log.Info("导出学习数据", "folders", len(data.Folders), "pages", len(data.Pages),
		"records", len(data.LearningRecords), "attempts", len(data.QuizAttempts), "ip", clientIP(r))
}
