package db

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TrashKeep 是回收站文件的保留期。删除前的归档只是「防止不可逆」，
// 不是长期存储：过了这个时间自动清理。
const TrashKeep = 30 * 24 * time.Hour

// trashMeta 和归档文件放在一起，删掉之后还能知道它是谁、从哪来。
type trashMeta struct {
	PageID    string `json:"page_id"`
	FolderID  int64  `json:"folder_id"`
	Filename  string `json:"filename"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Source    string `json:"source"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	DeletedAt int64  `json:"deleted_at"`
	Actor     string `json:"actor"`
}

// ArchivePage 在真正删除之前，把课件正文和元数据写到 <data>/trash/ 下。
// 返回相对数据目录的路径（如 trash/20261124-195000__3__01.html）。
//
// 调用方必须「归档失败就不删」：宁可删除失败，也不能悄悄丢内容。
func (s *Store) ArchivePage(ctx context.Context, q Querier, dataDir, pageID, actor string, now time.Time) (string, error) {
	page, err := s.PageByIDWithHTML(ctx, q, pageID)
	if err != nil {
		return "", err
	}

	dir := filepath.Join(dataDir, "trash")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}

	stamp := now.UTC().Format("20060102-150405")
	// 文件名本身带 .html，去掉再拼，避免 xxx.html.html。
	safe := strings.TrimSuffix(strings.TrimSuffix(sanitizeForFilename(page.Filename), ".html"), ".htm")
	base := fmt.Sprintf("%s__%d__%s", stamp, page.FolderID, safe)
	path := filepath.Join(dir, base+".html")
	for i := 1; ; i++ {
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("%s-%d.html", base, i))
	}

	// 0600：里面是课件正文，可能包含私有内容。
	if err := os.WriteFile(path, page.HTML, 0o600); err != nil {
		return "", err
	}
	meta := trashMeta{
		PageID:    page.ID,
		FolderID:  page.FolderID,
		Filename:  page.Filename,
		Title:     page.Title,
		Size:      page.Size,
		SHA256:    page.SHA256,
		Source:    page.Source,
		CreatedAt: page.CreatedAt,
		UpdatedAt: page.UpdatedAt,
		DeletedAt: now.Unix(),
		Actor:     actor,
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(strings.TrimSuffix(path, ".html")+".json", raw, 0o600); err != nil {
		return "", err
	}
	return filepath.Join("trash", filepath.Base(path)), nil
}

// PruneTrash 删除超过 keep 的归档（含配套 json），返回删除数量。
func PruneTrash(dataDir string, keep time.Duration, now time.Time) (int, error) {
	dir := filepath.Join(dataDir, "trash")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) <= keep {
			continue
		}
		base := filepath.Join(dir, e.Name())
		if err := os.Remove(base); err != nil {
			return removed, err
		}
		_ = os.Remove(strings.TrimSuffix(base, ".html") + ".json")
		removed++
	}
	return removed, nil
}

func sanitizeForFilename(name string) string {
	out := strings.NewReplacer("/", "_", "\\", "_", "\x00", "_").Replace(name)
	if out == "" {
		return "page.html"
	}
	return out
}
