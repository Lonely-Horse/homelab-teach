package main

import (
	"bufio"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"homelab-teach/internal/config"
	"homelab-teach/internal/db"
	"homelab-teach/internal/server"

	teachAuth "homelab-teach/internal/auth"
)

//go:embed web
var webFiles embed.FS

func main() {
	hashMode := flag.Bool("hash", false, "生成管理员凭证常量后退出")
	addr := flag.String("addr", "127.0.0.1:4399", "监听地址")
	dbPath := flag.String("db", "./data/app.db", "SQLite 文件路径")
	dev := flag.Bool("dev", false, "开发模式：cookie 不设 Secure，域名用 localhost")

	mcpCreate := flag.String("mcp-token-create", "", "创建 MCP token（值为名称），明文只打印一次后退出")
	mcpScopes := flag.String("mcp-token-scopes", "folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage", "MCP token 权限，逗号或空格分隔")
	mcpRoot := flag.String("mcp-token-root", "AI-Inbox", "MCP token 的根目录（相对站点根，不存在则创建为私有）")
	mcpDays := flag.Int("mcp-token-days", 90, "MCP token 有效天数")
	mcpList := flag.Bool("mcp-token-list", false, "列出 MCP token 后退出")
	mcpRevoke := flag.String("mcp-token-revoke", "", "按 id 或唯一 id 前缀撤销 MCP token 后退出")
	flag.Parse()

	if *hashMode {
		runHash()
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load(*addr, *dbPath, *dev)
	if err != nil {
		logger.Error("配置加载失败", "err", err)
		os.Exit(1)
	}
	if cfg.DevMode {
		logger.Warn("开发模式：cookie 未设置 Secure")
	}

	store, err := db.Open(cfg.DBPath)
	if err != nil {
		logger.Error("打开数据库失败", "err", err)
		os.Exit(1)
	}
	defer store.Close()

	migrateCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = store.Migrate(migrateCtx)
	cancel()
	if err != nil {
		logger.Error("数据库迁移失败", "err", err)
		os.Exit(1)
	}

	webFS, err := fs.Sub(webFiles, "web")
	if err != nil {
		logger.Error("加载前端资源失败", "err", err)
		os.Exit(1)
	}

	if *mcpCreate != "" || *mcpList || *mcpRevoke != "" {
		err := runMCPTokenCommand(store, mcpTokenCommand{
			createName: *mcpCreate,
			scopes:     *mcpScopes,
			root:       *mcpRoot,
			days:       *mcpDays,
			list:       *mcpList,
			revoke:     *mcpRevoke,
		})
		if err != nil {
			logger.Error("MCP token 操作失败", "err", err)
			os.Exit(1)
		}
		return
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.New(cfg, store, webFS, logger).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	if host, _, err := net.SplitHostPort(cfg.Addr); err == nil {
		if host == "" || host == "0.0.0.0" || host == "::" {
			logger.Warn("正在监听所有网卡；请确认宿主机端口只发布到 127.0.0.1 或 Tailscale 地址")
		}
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("服务启动", "addr", cfg.Addr, "db", cfg.DBPath)
		errCh <- srv.ListenAndServe()
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("服务异常退出", "err", err)
			os.Exit(1)
		}
	case sig := <-sigCh:
		logger.Info("收到退出信号", "signal", sig.String())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("优雅关闭失败", "err", err)
			_ = srv.Close()
		}
	}
}

func runHash() {
	fmt.Fprintln(os.Stderr, "生成管理员凭证。注意：密码输入会回显，请确保周围无人。")
	fmt.Fprint(os.Stderr, "管理员密码: ")
	reader := bufio.NewReader(os.Stdin)
	pwd, err := reader.ReadString('\n')
	if err != nil && pwd == "" {
		fmt.Fprintln(os.Stderr, "读取密码失败:", err)
		os.Exit(1)
	}
	pwd = strings.TrimRight(pwd, "\r\n")
	if pwd == "" {
		fmt.Fprintln(os.Stderr, "密码不能为空")
		os.Exit(1)
	}
	if len(pwd) < 20 {
		fmt.Fprintln(os.Stderr, "警告：密码少于 20 字符，建议使用 20 位以上随机串。")
	}

	salt, hash, secret, err := config.GenerateCredentials(pwd, 600000)
	if err != nil {
		fmt.Fprintln(os.Stderr, "生成失败:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "\n把下面这段粘贴进 internal/config/config.go：")
	fmt.Fprintln(os.Stderr)
	fmt.Println(config.CredentialBlock(salt, hash, secret, 600000))
}

type mcpTokenCommand struct {
	createName string
	scopes     string
	root       string
	days       int
	list       bool
	revoke     string
}

func runMCPTokenCommand(store *db.Store, cmd mcpTokenCommand) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	switch {
	case cmd.list:
		return listMCPTokens(ctx, store)
	case cmd.revoke != "":
		return revokeMCPToken(ctx, store, cmd.revoke)
	case cmd.createName != "":
		return createMCPToken(ctx, store, cmd)
	default:
		return errors.New("no command given")
	}
}

func listMCPTokens(ctx context.Context, store *db.Store) error {
	tokens, err := store.ListMCPTokens(ctx, store.DB)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		fmt.Fprintln(os.Stderr, "还没有 MCP token。用 -mcp-token-create 名称 创建。")
		return nil
	}
	now := time.Now().Unix()
	fmt.Printf("%-28s %-16s %-24s %-40s %-10s %s\n", "ID", "NAME", "PREFIX", "SCOPES", "STATUS", "EXPIRES")
	for _, t := range tokens {
		status := "active"
		switch {
		case t.RevokedAt != 0:
			status = "revoked"
		case now >= t.ExpiresAt:
			status = "expired"
		}
		fmt.Printf("%-28s %-16s %-24s %-40s %-10s %s\n",
			t.ID, t.Name, t.Prefix, t.Scopes, status,
			time.Unix(t.ExpiresAt, 0).UTC().Format("2006-01-02 15:04"))
	}
	return nil
}

func revokeMCPToken(ctx context.Context, store *db.Store, arg string) error {
	arg = strings.TrimSpace(arg)
	tokens, err := store.ListMCPTokens(ctx, store.DB)
	if err != nil {
		return err
	}
	var matches []db.MCPToken
	for _, t := range tokens {
		if t.ID == arg || strings.HasPrefix(t.ID, arg) {
			matches = append(matches, t)
		}
	}
	switch len(matches) {
	case 0:
		return fmt.Errorf("没有匹配的 token: %s", arg)
	case 1:
	default:
		for _, t := range matches {
			fmt.Fprintf(os.Stderr, "  候选: %s  %s\n", t.ID, t.Name)
		}
		return errors.New("前缀匹配到多个 token，请给更长的 id")
	}
	if err := store.RevokeMCPToken(ctx, store.DB, matches[0].ID, time.Now().Unix()); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "已撤销: %s  %s\n", matches[0].ID, matches[0].Name)
	return nil
}

func createMCPToken(ctx context.Context, store *db.Store, cmd mcpTokenCommand) error {
	scopes := teachAuth.ParseScopes(cmd.scopes)
	if len(scopes) == 0 {
		return errors.New("至少要给一个 scope")
	}
	for _, sc := range scopes {
		if !teachAuth.ValidMCPScopes[sc] {
			return fmt.Errorf("未知 scope: %s", sc)
		}
	}
	if cmd.days < 1 {
		return errors.New("有效天数至少为 1")
	}

	rootID := int64(1)
	rootPath := strings.Trim(strings.TrimSpace(cmd.root), "/")
	if rootPath != "" {
		for _, name := range strings.Split(rootPath, "/") {
			if name == "" || name == "." || name == ".." {
				return fmt.Errorf("非法根目录: %q", cmd.root)
			}
			f, err := store.FindOrCreatePrivateFolder(ctx, rootID, name)
			if err != nil {
				return err
			}
			rootID = f.ID
		}
	} else {
		fmt.Fprintln(os.Stderr, "警告：根目录为空，token 将拥有整个站点的写权限。")
	}

	tok, err := teachAuth.NewMCPToken()
	if err != nil {
		return err
	}
	now := time.Now()
	expires := now.Add(time.Duration(cmd.days) * 24 * time.Hour)

	row := &db.MCPToken{
		ID:           tok.ID,
		Name:         cmd.createName,
		TokenHash:    tok.Hash,
		Prefix:       tok.Prefix,
		Scopes:       strings.Join(scopes, " "),
		RootFolderID: rootID,
		CreatedAt:    now.Unix(),
		ExpiresAt:    expires.Unix(),
	}
	if err := store.CreateMCPToken(ctx, store.DB, row); err != nil {
		return err
	}

	fmt.Fprintln(os.Stderr, "MCP token 已创建。明文只显示这一次，丢了就重新建。")
	fmt.Fprintf(os.Stderr, "  id      : %s\n", tok.ID)
	fmt.Fprintf(os.Stderr, "  scopes  : %s\n", row.Scopes)
	fmt.Fprintf(os.Stderr, "  root    : %s (folder_id=%d)\n", rootPath, rootID)
	fmt.Fprintf(os.Stderr, "  expires : %s\n\n", expires.UTC().Format(time.RFC3339))
	fmt.Println(tok.Plain)
	return nil
}
