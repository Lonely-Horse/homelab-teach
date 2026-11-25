package db

import "context"

// InsertAudit 记一条 MCP 工具调用。目前只有 get_lesson 写审计。
func (s *Store) InsertAudit(ctx context.Context, q Querier, tokenID, tool, pageID string, now int64) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO mcp_audit(token_id, tool, page_id, created_at) VALUES (?, ?, ?, ?)`,
		tokenID, tool, pageID, now)
	return err
}

// CleanupAudit 删除 cutoff 之前的审计记录，返回删除行数。
// 目前只在启动时调用一次（程序里没有常驻定时器）。
func (s *Store) CleanupAudit(ctx context.Context, q Querier, cutoff int64) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM mcp_audit WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
