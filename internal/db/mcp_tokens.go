package db

import (
	"context"
	"database/sql"
	"errors"
)

// MCPToken 是给 AI 客户端使用的受限凭证。
// Scopes 以空格分隔；RootFolderID 决定这把 token 能操作哪个子树。
type MCPToken struct {
	ID           string
	Name         string
	TokenHash    string
	Prefix       string
	Scopes       string
	RootFolderID int64
	CreatedAt    int64
	LastUsedAt   int64
	ExpiresAt    int64
	RevokedAt    int64
}

const mcpTokenCols = `id, name, token_hash, prefix, scopes, root_folder_id,
	created_at, last_used_at, expires_at, revoked_at`

func (s *Store) CreateMCPToken(ctx context.Context, q Querier, t *MCPToken) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO mcp_tokens(`+mcpTokenCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Name, t.TokenHash, t.Prefix, t.Scopes, t.RootFolderID,
		t.CreatedAt, t.LastUsedAt, t.ExpiresAt, t.RevokedAt)
	return err
}

func (s *Store) MCPTokenByHash(ctx context.Context, q Querier, hash string) (*MCPToken, error) {
	var t MCPToken
	err := q.QueryRowContext(ctx,
		`SELECT `+mcpTokenCols+` FROM mcp_tokens WHERE token_hash = ?`, hash).
		Scan(&t.ID, &t.Name, &t.TokenHash, &t.Prefix, &t.Scopes, &t.RootFolderID,
			&t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) ListMCPTokens(ctx context.Context, q Querier) ([]MCPToken, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+mcpTokenCols+` FROM mcp_tokens ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MCPToken
	for rows.Next() {
		var t MCPToken
		if err := rows.Scan(&t.ID, &t.Name, &t.TokenHash, &t.Prefix, &t.Scopes, &t.RootFolderID,
			&t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) RevokeMCPToken(ctx context.Context, q Querier, id string, now int64) error {
	res, err := q.ExecContext(ctx,
		`UPDATE mcp_tokens SET revoked_at = ? WHERE id = ? AND revoked_at = 0`, now, id)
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

// TouchMCPToken 只在 last_used_at 较旧时更新，避免每个请求都写一次 SQLite。
func (s *Store) TouchMCPToken(ctx context.Context, q Querier, id string, now int64) error {
	_, err := q.ExecContext(ctx,
		`UPDATE mcp_tokens SET last_used_at = ? WHERE id = ? AND ? - last_used_at >= 300`,
		now, id, now)
	return err
}

// FindOrCreatePrivateFolder 用于 CLI 首次创建 AI-Inbox。
func (s *Store) FindOrCreatePrivateFolder(ctx context.Context, parentID int64, name string) (*Folder, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx,
		`SELECT id FROM folders WHERE parent_id = ? AND name = ?`, parentID, name).Scan(&id)
	if err == nil {
		return s.Folder(ctx, s.DB, id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	err = s.DB.QueryRowContext(ctx,
		`INSERT INTO folders(parent_id, name, is_public, sort, source) VALUES (?, ?, 0, 0, ?) RETURNING id`,
		parentID, name, SourceMCP).Scan(&id)
	if err != nil {
		if IsUniqueViolation(err) {
			return s.FindOrCreatePrivateFolder(ctx, parentID, name)
		}
		return nil, err
	}
	return &Folder{ID: id, ParentID: parentID, Name: name, IsPublic: intPtr(0), Source: SourceMCP}, nil
}

func intPtr(v int) *int { return &v }
