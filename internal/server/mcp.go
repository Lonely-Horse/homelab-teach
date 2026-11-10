package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	sdkAuth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	teachAuth "homelab-teach/internal/auth"
	"homelab-teach/internal/db"
)

const (
	mcpMaxBodyBytes  = 32 << 20
	mcpMaxDepth      = 16
	mcpMaxBatchFiles = 50
)

var errMCPFolderNotFound = errors.New("folder not found")

type mcpEndpoint struct {
	handler http.Handler
}

func newMCPEndpoint(s *Server) *mcpEndpoint {
	mcpServer := mcp.NewServer(&mcp.Implementation{
		Name:    "homelab-teach",
		Version: "1.0.0",
	}, &mcp.ServerOptions{
		Logger:       s.log,
		Instructions: "Manage course folders and single-file HTML lessons under this token's root folder. Call list_folders or search_lessons first, then reuse an existing path; do not invent near-duplicate folder names. Lessons are discoverable through list_lessons and search_lessons, and each result reports source: lessons with source=admin were uploaded by a human and are read-only for MCP -- they cannot be overwritten, renamed, moved or deleted. Only lessons with source=mcp can be managed. Folders created by MCP are private by default (they do not inherit the parent) and can be switched with set_folder_visibility, but only when their subtree contains no admin lesson.",
	})

	registerMCPTools(mcpServer, s)

	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpServer
	}, &mcp.StreamableHTTPOptions{
		JSONResponse:               true,
		SessionTimeout:             30 * time.Minute,
		Logger:                     s.log,
		DisableLocalhostProtection: true,
	})

	// RikkaHub 等较老的客户端仍可能只支持 HTTP+SSE 传输。
	// 同时挂 /sse，二者共用同一个 MCP Server 和同一套 Bearer 校验。
	sse := mcp.NewSSEHandler(func(*http.Request) *mcp.Server {
		return mcpServer
	}, &mcp.SSEOptions{
		DisableLocalhostProtection: true,
	})

	core := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, mcpMaxBodyBytes)
		if strings.HasPrefix(r.URL.Path, "/sse") {
			sse.ServeHTTP(w, r)
			return
		}
		streamable.ServeHTTP(w, r)
	})

	authMiddleware := sdkAuth.RequireBearerToken(s.verifyMCPToken, nil)
	return &mcpEndpoint{handler: authMiddleware(s.mcpLimit(core))}
}

func (s *Server) verifyMCPToken(ctx context.Context, token string, _ *http.Request) (*sdkAuth.TokenInfo, error) {
	if !strings.HasPrefix(token, teachAuth.MCPTokenPrefix) {
		return nil, fmt.Errorf("%w: invalid token", sdkAuth.ErrInvalidToken)
	}

	t, err := s.store.MCPTokenByHash(ctx, s.store.DB, teachAuth.HashMCPToken(token))
	if errors.Is(err, db.ErrNotFound) {
		return nil, fmt.Errorf("%w: invalid token", sdkAuth.ErrInvalidToken)
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	if t.RevokedAt != 0 {
		return nil, fmt.Errorf("%w: token revoked", sdkAuth.ErrInvalidToken)
	}
	if t.ExpiresAt == 0 || now >= t.ExpiresAt {
		return nil, fmt.Errorf("%w: token expired", sdkAuth.ErrInvalidToken)
	}

	if now-t.LastUsedAt >= 300 {
		_ = s.store.TouchMCPToken(ctx, s.store.DB, t.ID, now)
	}

	return &sdkAuth.TokenInfo{
		Scopes:     teachAuth.ParseScopes(t.Scopes),
		Expiration: time.Unix(t.ExpiresAt, 0),
		UserID:     t.ID,
		Extra: map[string]any{
			"token_id":       t.ID,
			"token_name":     t.Name,
			"root_folder_id": t.RootFolderID,
		},
	}, nil
}

func tokenInfo(req *mcp.CallToolRequest) (*sdkAuth.TokenInfo, error) {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return nil, errors.New("missing bearer token context")
	}
	return req.Extra.TokenInfo, nil
}

func tokenRootID(ti *sdkAuth.TokenInfo) (int64, error) {
	if ti == nil || ti.Extra == nil {
		return 0, errors.New("missing token root")
	}
	root, ok := ti.Extra["root_folder_id"].(int64)
	if !ok || root <= 0 {
		return 0, errors.New("invalid token root")
	}
	return root, nil
}

func requireScope(ti *sdkAuth.TokenInfo, scope string) error {
	if ti == nil {
		return errors.New("missing token context")
	}
	for _, s := range ti.Scopes {
		if s == scope {
			return nil
		}
	}
	return fmt.Errorf("insufficient scope: %s required", scope)
}

func mcpClientIP(req *mcp.CallToolRequest) string {
	if req == nil || req.Extra == nil || req.Extra.Header == nil {
		return ""
	}
	if xff := req.Extra.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	return strings.TrimSpace(req.Extra.Header.Get("X-Real-IP"))
}

// splitFolderPath 把相对路径切成文件夹名。它不做创建，只做边界校验。
func splitFolderPath(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, "/")
	if raw == "" {
		return nil, nil
	}
	if strings.Contains(raw, "\\") || strings.ContainsRune(raw, 0) {
		return nil, errors.New("invalid folder path")
	}
	parts := strings.Split(raw, "/")
	if len(parts) > mcpMaxDepth {
		return nil, fmt.Errorf("folder path is deeper than %d levels", mcpMaxDepth)
	}
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." || strings.Contains(p, "..") {
			return nil, errors.New("invalid folder path")
		}
		if utf8.RuneCountInString(p) > 64 {
			return nil, fmt.Errorf("folder name is longer than 64 characters: %q", p)
		}
		parts[i] = p
	}
	return parts, nil
}

// resolveFolder 从 token 根目录出发解析相对路径。
// create=false 时找不到就返回 errMCPFolderNotFound；create=true 时复用导入链路的 ensureFolders。
func (s *Server) resolveFolder(ctx context.Context, q db.Querier, rootID int64, rawPath string, create bool, created *[]string) (*db.Folder, error) {
	root, err := s.store.Folder(ctx, q, rootID)
	if errors.Is(err, db.ErrNotFound) {
		return nil, fmt.Errorf("%w: token root folder no longer exists", errMCPFolderNotFound)
	}
	if err != nil {
		return nil, err
	}

	segs, err := splitFolderPath(rawPath)
	if err != nil {
		return nil, err
	}
	if len(segs) == 0 {
		return root, nil
	}

	if create {
		id, err := s.ensureFolders(ctx, q, rootID, segs, created, db.SourceMCP, intPtr(0))
		if err != nil {
			return nil, err
		}
		return s.store.Folder(ctx, q, id)
	}

	cur := rootID
	for _, name := range segs {
		var id int64
		err := q.QueryRowContext(ctx,
			`SELECT id FROM folders WHERE parent_id = ? AND name = ?`, cur, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: %s", errMCPFolderNotFound, strings.Join(segs, "/"))
		}
		if err != nil {
			return nil, err
		}
		cur = id
	}
	return s.store.Folder(ctx, q, cur)
}
