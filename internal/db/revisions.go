package db

import (
	"context"
	"database/sql"
	"errors"
)

// Revision 是一个历史版本的元数据（列表用，不含 HTML）。
type Revision struct {
	ID        int64
	PageID    string
	Title     string
	Size      int64
	SHA256    string
	CreatedAt int64
}

const revisionCols = `id, page_id, title, size, sha256, created_at`

// SnapshotPage 把课件当前的 title/html/size/sha256 存成一版。
// 用 INSERT ... SELECT 在库里完成，避免把 8MB 的 HTML 读到进程里再写回去。
func (s *Store) SnapshotPage(ctx context.Context, q Querier, pageID string, now int64) error {
	res, err := q.ExecContext(ctx,
		`INSERT INTO page_revisions(page_id, title, html, size, sha256, created_at)
		 SELECT id, title, html, size, sha256, ? FROM pages WHERE id = ?`,
		now, pageID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Revisions 按 id 倒序返回版本元数据（最新在前）。
func (s *Store) Revisions(ctx context.Context, q Querier, pageID string, limit int) ([]Revision, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := q.QueryContext(ctx,
		`SELECT `+revisionCols+` FROM page_revisions WHERE page_id = ? ORDER BY id DESC LIMIT ?`,
		pageID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Revision, 0, limit)
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.ID, &r.PageID, &r.Title, &r.Size, &r.SHA256, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RevisionWithHTML 取一版完整内容（回滚用）。
func (s *Store) RevisionWithHTML(ctx context.Context, q Querier, pageID string, revID int64) (*Revision, []byte, error) {
	r := &Revision{}
	var html []byte
	err := q.QueryRowContext(ctx,
		`SELECT `+revisionCols+`, html FROM page_revisions WHERE id = ? AND page_id = ?`,
		revID, pageID).Scan(&r.ID, &r.PageID, &r.Title, &r.Size, &r.SHA256, &r.CreatedAt, &html)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	return r, html, nil
}

// TrimRevisions 每份课件只保留最近 keep 版。
func (s *Store) TrimRevisions(ctx context.Context, q Querier, pageID string, keep int) (int64, error) {
	if keep < 1 {
		keep = 3
	}
	res, err := q.ExecContext(ctx,
		`DELETE FROM page_revisions
		 WHERE page_id = ? AND id NOT IN (
		   SELECT id FROM page_revisions WHERE page_id = ? ORDER BY id DESC LIMIT ?
		 )`, pageID, pageID, keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
