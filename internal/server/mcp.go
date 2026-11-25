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
		Logger: s.log,
		Instructions: "Manage course folders and single-file HTML lessons under this token's root folder. Call list_folders or search_lessons first, then reuse an existing path; do not invent near-duplicate folder names. Lessons are discoverable through list_lessons and search_lessons, and each result reports source. A token whose root is the site root (\"/\") acts as a second admin: it can overwrite, rename, move and delete any lesson, including ones uploaded by the human, because the previous content is kept as a revision and every delete is archived to data/trash before it happens. A token scoped to a sub-folder can only manage lessons with source=mcp; human-uploaded lessons are read-only for it. Folders created by MCP are private by default (they do not inherit the parent) and can be switched with set_folder_visibility, but only when their subtree contains no admin lesson. A folder whose MISSION is set by the human is a course root: use get_course_meta to read its MISSION, notes and recent learning records, set_course_meta to update the notes (MISSION is human-only), and append_learning_record / list_learning_records to keep the study log. Learning records are append-only: there is no tool to edit or delete them." +
			"\n\n" + lessonGuideBrief,
	})

	registerMCPTools(mcpServer, s)
	registerGuideResource(mcpServer, s)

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
		// 工具返回的绝对链接由请求本身推出来，不写死域名：
		// 反代没透传这些头时，用本次连接实际用的 Host/协议兜底。
		if r.Header.Get("X-Forwarded-Host") == "" {
			r.Header.Set("X-Forwarded-Host", r.Host)
		}
		if r.Header.Get("X-Forwarded-Proto") == "" {
			if r.TLS != nil {
				r.Header.Set("X-Forwarded-Proto", "https")
			} else {
				r.Header.Set("X-Forwarded-Proto", "http")
			}
		}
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
	// ExpiresAt == 0 表示永不过期（用户显式建的长期 token）。
	if t.ExpiresAt != 0 && now >= t.ExpiresAt {
		return nil, fmt.Errorf("%w: token expired", sdkAuth.ErrInvalidToken)
	}

	if now-t.LastUsedAt >= 300 {
		_ = s.store.TouchMCPToken(ctx, s.store.DB, t.ID, now)
	}

	// SDK 的 Bearer 中间件要求 Expiration 必须是「未来时间」，零值会被当成
	// “missing expiration” 拒掉。永不过期的 token 在库里是 0，这里给一个
	// 远未来时间只为过 SDK 那道检查；真正的判定在上面的 DB 字段上。
	exp := time.Unix(t.ExpiresAt, 0)
	if t.ExpiresAt == 0 {
		exp = time.Now().Add(100 * 365 * 24 * time.Hour)
	}
	return &sdkAuth.TokenInfo{
		Scopes:     teachAuth.ParseScopes(t.Scopes),
		Expiration: exp,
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

// mcpBaseURL 拼可点击的绝对链接：配置了站点地址就用它（生产唯一真相），
// 没配就从本次 MCP 请求的 X-Forwarded-Host/Proto 推导。
func (s *Server) mcpBaseURL(req *mcp.CallToolRequest) string {
	if s.cfg != nil && s.cfg.Origin != "" {
		return s.cfg.Origin
	}
	if req == nil || req.Extra == nil || req.Extra.Header == nil {
		return ""
	}
	host := strings.TrimSpace(req.Extra.Header.Get("X-Forwarded-Host"))
	if i := strings.IndexByte(host, ','); i >= 0 {
		host = strings.TrimSpace(host[:i])
	}
	if host == "" {
		return ""
	}
	proto := strings.ToLower(strings.TrimSpace(req.Extra.Header.Get("X-Forwarded-Proto")))
	if proto != "https" {
		proto = "http"
	}
	return proto + "://" + host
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
			// 子目录 token 最常见的困惑就是「看得见别人目录、写不进去」。
			// 直接把根目录名字写进错误里，AI 才知道是权限边界而不是路径打错。
			if rootID != 1 {
				return nil, fmt.Errorf("%w: %s (this token is rooted at %q; only a site-root token can reach it)",
					errMCPFolderNotFound, strings.Join(segs, "/"), root.Name)
			}
			return nil, fmt.Errorf("%w: %s", errMCPFolderNotFound, strings.Join(segs, "/"))
		}
		if err != nil {
			return nil, err
		}
		cur = id
	}
	return s.store.Folder(ctx, q, cur)
}
