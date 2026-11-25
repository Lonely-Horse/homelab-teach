package db

import "context"

// TouchPageView 记一次打开。同一天同一课件只保留一条，
// 重复打开只把时间往前推（用于「上次学到哪」）。
// day 由调用方按本地时区格式化，这里不做时区转换。
func (s *Store) TouchPageView(ctx context.Context, q Querier, pageID, day string, now int64) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO page_views(page_id, day, viewed_at) VALUES (?, ?, ?)
		 ON CONFLICT(page_id, day) DO UPDATE SET viewed_at = excluded.viewed_at`,
		pageID, day, now)
	return err
}
