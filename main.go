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
	"path/filepath"
	"strconv"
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

// 写作规范只有一份：四层加载（instructions / resource / prompt / tool）和
// /guide 页面都读这份内容，避免改了一处忘了另一处。
//
//go:embed document/homelab-teach-LESSON-FORMAT.md
var lessonGuideDoc string

func main() {
	hashMode := flag.Bool("hash", false, "生成管理员凭证并写入 internal/config/secrets.local.go 后退出")
	addr := flag.String("addr", "127.0.0.1:4399", "监听地址")
	dbPath := flag.String("db", "./data/app.db", "SQLite 文件路径")
	origin := flag.String("origin", os.Getenv("TEACH_ORIGIN"),
		"可选：站点地址（如 https://teach.example.com，生产必须 https）；留空则按请求头推导")
	// 默认（不加任何模式参数）就是生产模式：origin 必须 https、cookie 带 Secure。
	// 本地调试加 -local（-dev 保留为旧命令的别名）。
	localFlag := flag.Bool("local", envBool("TEACH_LOCAL"), "本地模式：允许 http，cookie 不设 Secure")
	devFlag := flag.Bool("dev", false, "等同 -local（兼容旧命令）")

	mcpCreate := flag.String("mcp-token-create", "", "创建 MCP token（值为名称），明文只打印一次后退出")
	mcpScopes := flag.String("mcp-token-scopes", "folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage", "MCP token 权限，逗号或空格分隔；写 all 等于全部 scope")
	mcpRoot := flag.String("mcp-token-root", "AI-Inbox", "MCP token 的根目录（相对站点根，不存在则创建为私有）")
	mcpDays := flag.Int("mcp-token-days", -1, "有效天数：0=永不过期，不填则管理员默认 0、普通默认 90")
	mcpAdmin := flag.String("mcp-token-admin", "", "一键管理员 token（值为名称）：root=/、全部 scope、默认永不过期")
	mcpList := flag.Bool("mcp-token-list", false, "列出 MCP token 后退出")
	mcpRevoke := flag.String("mcp-token-revoke", "", "按 id 或唯一 id 前缀撤销 MCP token 后退出")
	flag.Parse()

	if *hashMode {
		runHash()
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load(*addr, *dbPath, *origin, *localFlag || *devFlag)
	if err != nil {
		logger.Error("配置加载失败", "err", err)
		os.Exit(1)
	}
	if cfg.DevMode {
		logger.Warn("本地模式：允许 http，cookie 未设置 Secure")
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

	// 读正文审计只留 90 天。程序里没有常驻定时器，所以清理放在启动时。
	auditCtx, auditCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if n, err := store.CleanupAudit(auditCtx, store.DB, time.Now().Add(-90*24*time.Hour).Unix()); err != nil {
		logger.Warn("清理审计记录失败", "err", err)
	} else if n > 0 {
		logger.Info("清理过期审计记录", "rows", n)
	}
	auditCancel()

	// 删除前归档的回收站只留 30 天；同样在启动时清一次。
	if n, err := db.PruneTrash(filepath.Dir(cfg.DBPath), db.TrashKeep, time.Now()); err != nil {
		logger.Warn("清理回收站失败", "err", err)
	} else if n > 0 {
		logger.Info("清理过期回收站文件", "rows", n)
	}

	webFS, err := fs.Sub(webFiles, "web")
	if err != nil {
		logger.Error("加载前端资源失败", "err", err)
		os.Exit(1)
	}

	if *mcpCreate != "" || *mcpAdmin != "" || *mcpList || *mcpRevoke != "" {
		err := runMCPTokenCommand(store, mcpTokenCommand{
			createName: *mcpCreate,
			adminName:  *mcpAdmin,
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
		Handler:           server.New(cfg, store, webFS, lessonGuideDoc, logger).Handler(),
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

	// 每日自动备份：启动时先保证今天有一份，之后每小时看一次要不要补。
	// 这是全项目唯一的常驻 goroutine，退出时用 cancel 收掉。
	backupCtx, backupCancel := context.WithCancel(context.Background())
	defer backupCancel()
	go dailyBackupLoop(backupCtx, store, filepath.Dir(cfg.DBPath), logger)

	errCh := make(chan error, 1)
	go func() {
		originLog := cfg.Origin
		if originLog == "" {
			originLog = "(按请求头推导)"
		}
		logger.Info("服务启动", "addr", cfg.Addr, "origin", originLog, "db", cfg.DBPath, "local", cfg.DevMode)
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
	fmt.Fprintln(os.Stderr, "生成管理员凭证并写入 internal/config/secrets.local.go。")

	// 先确认在仓库根目录，否则让人白输一次密码。
	path := filepath.Join("internal", "config", "secrets.local.go")
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		fmt.Fprintln(os.Stderr, "找不到 internal/config 目录；请在仓库根目录运行 `go run . -hash`。")
		os.Exit(1)
	}

	fmt.Fprintln(os.Stderr, "注意：密码输入会回显，请确保周围无人。")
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

	salt, hash, secret, err := config.GenerateCredentials(pwd)
	if err != nil {
		fmt.Fprintln(os.Stderr, "生成失败:", err)
		os.Exit(1)
	}

	// 覆盖前留一份旧凭证：密码打错时还能切回去。
	// 时间戳只到秒，同一秒内连跑两次会撞名；撞上就加序号，绝不覆盖已有备份。
	if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
		stamp := time.Now().Format("20060102-150405")
		bak := path + ".bak-" + stamp
		for i := 1; ; i++ {
			if _, statErr := os.Stat(bak); os.IsNotExist(statErr) {
				break
			}
			bak = path + ".bak-" + stamp + "-" + strconv.Itoa(i)
		}
		if err := os.WriteFile(bak, old, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "备份旧凭证失败，已中止:", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "旧凭证已备份到 %s\n", bak)
	}
	if err := os.WriteFile(path, []byte(config.SecretsLocalFile(salt, hash, secret)), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		os.Exit(1)
	}
	// WriteFile 不会修改已存在文件的权限，这里显式收紧一次。
	if err := os.Chmod(path, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "设置文件权限失败:", err)
		os.Exit(1)
	}

	abs, _ := filepath.Abs(path)
	fmt.Fprintln(os.Stderr, "\n已写入 "+abs+"（权限 0600）。")
	fmt.Fprintln(os.Stderr, "该文件已被 .gitignore 忽略，不要提交、不要贴到聊天里。")
	fmt.Fprintln(os.Stderr, "用 `go run .` 的话下次启动自动生效；用编译好的二进制或 Docker 镜像，要重新 build。")
}

type mcpTokenCommand struct {
	createName string
	adminName  string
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
	case cmd.adminName != "":
		return createAdminMCPToken(ctx, store, cmd)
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
	fmt.Printf("%-28s %-16s %-24s %-40s %-10s %-16s %s\n",
		"ID", "NAME", "PREFIX", "SCOPES", "STATUS", "LAST USED", "EXPIRES")
	for _, t := range tokens {
		status := "active"
		switch {
		case t.RevokedAt != 0:
			status = "revoked"
		case t.ExpiresAt != 0 && now >= t.ExpiresAt:
			status = "expired"
		}
		expires := "never"
		if t.ExpiresAt != 0 {
			expires = time.Unix(t.ExpiresAt, 0).UTC().Format("2006-01-02 15:04")
		}
		lastUsed := "never"
		if t.LastUsedAt != 0 {
			lastUsed = time.Unix(t.LastUsedAt, 0).UTC().Format("2006-01-02 15:04")
		}
		fmt.Printf("%-28s %-16s %-24s %-40s %-10s %-16s %s\n",
			t.ID, t.Name, t.Prefix, t.Scopes, status, lastUsed, expires)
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
	scopes := expandScopes(cmd.scopes)
	days := cmd.days
	if days < 0 {
		days = 90
	}
	return issueMCPToken(ctx, store, cmd.createName, cmd.root, scopes, days)
}

// createAdminMCPToken 是「一键管理员」：root=/、全部 scope，默认永不过期。
func createAdminMCPToken(ctx context.Context, store *db.Store, cmd mcpTokenCommand) error {
	days := cmd.days
	if days < 0 {
		days = 0
	}
	return issueMCPToken(ctx, store, cmd.adminName, "/", teachAuth.AllMCPScopes(), days)
}

// expandScopes 支持 scopes=all（或 admin）的简写。
func expandScopes(raw string) []string {
	for _, s := range teachAuth.ParseScopes(raw) {
		if s == "all" || s == "admin" {
			return teachAuth.AllMCPScopes()
		}
	}
	return teachAuth.ParseScopes(raw)
}

func issueMCPToken(ctx context.Context, store *db.Store, name, rootPath string, scopes []string, days int) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("token 名称不能为空")
	}
	if len(scopes) == 0 {
		return errors.New("至少要给一个 scope")
	}
	for _, sc := range scopes {
		if !teachAuth.ValidMCPScopes[sc] {
			return fmt.Errorf("未知 scope: %s", sc)
		}
	}
	if days < 0 {
		return errors.New("有效天数不能为负；0 表示永不过期")
	}

	rootID := int64(1)
	rootPath = strings.Trim(strings.TrimSpace(rootPath), "/")
	if rootPath != "" {
		for _, seg := range strings.Split(rootPath, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return fmt.Errorf("非法根目录: %q", rootPath)
			}
			f, err := store.FindOrCreatePrivateFolder(ctx, rootID, seg)
			if err != nil {
				return err
			}
			rootID = f.ID
		}
	} else {
		fmt.Fprintln(os.Stderr, "提示：root=/ —— 这个 token 等同第二个管理员，整站可读写。")
		fmt.Fprintln(os.Stderr, "      仍然受限：没有删目录的工具、改不了目录可见性（公开发布保留给人）；")
		fmt.Fprintln(os.Stderr, "      覆盖前内容进 page_revisions，删除前正文进 data/trash/。")
	}

	hasContent := false
	for _, sc := range scopes {
		if sc == "lessons:content" {
			hasContent = true
		}
	}
	// 读正文默认要有时限；只有站点根管理员 token 允许永久
	// （它本来就有整站写权限，再限制读正文没有意义）。
	if hasContent {
		if rootID != 1 {
			if err := teachAuth.ValidateContentScopeDays(scopes, days); err != nil {
				return err
			}
		} else if days > teachAuth.MaxContentScopeDays {
			return fmt.Errorf("含 lessons:content 的 token 有效期不能超过 %d 天（0=永不过期仅限站点根 token）", teachAuth.MaxContentScopeDays)
		}
	}

	tok, err := teachAuth.NewMCPToken()
	if err != nil {
		return err
	}
	now := time.Now()
	var expiresAt int64
	expiresLabel := "永不过期（丢了/泄露只能手动撤销）"
	if days > 0 {
		expiresAt = now.Add(time.Duration(days) * 24 * time.Hour).Unix()
		expiresLabel = time.Unix(expiresAt, 0).UTC().Format(time.RFC3339)
	}

	row := &db.MCPToken{
		ID:           tok.ID,
		Name:         name,
		TokenHash:    tok.Hash,
		Prefix:       tok.Prefix,
		Scopes:       strings.Join(scopes, " "),
		RootFolderID: rootID,
		CreatedAt:    now.Unix(),
		ExpiresAt:    expiresAt,
	}
	if err := store.CreateMCPToken(ctx, store.DB, row); err != nil {
		return err
	}

	rootLabel := rootPath
	if rootLabel == "" {
		rootLabel = "/（整站）"
	}
	fmt.Fprintln(os.Stderr, "MCP token 已创建。明文只显示这一次，丢了就重新建。")
	fmt.Fprintf(os.Stderr, "  id      : %s\n", tok.ID)
	fmt.Fprintf(os.Stderr, "  scopes  : %s\n", row.Scopes)
	fmt.Fprintf(os.Stderr, "  root    : %s (folder_id=%d)\n", rootLabel, rootID)
	fmt.Fprintf(os.Stderr, "  expires : %s\n", expiresLabel)
	if rootID == 1 && hasContent {
		fmt.Fprintln(os.Stderr, "  ⚠️ 这个 token 能读全文 + 改全站，可能还是永久的；泄露等于整站沦陷，先用 -mcp-token-list 记下 id。")
	}
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "客户端填：")
	fmt.Fprintln(os.Stderr, "  URL    : <你的站点>/mcp（本地 http://127.0.0.1:4399/mcp）")
	fmt.Fprintln(os.Stderr, "  Header : Authorization: Bearer <下面这一行>")
	fmt.Fprintln(os.Stderr, "")
	fmt.Println(tok.Plain)
	return nil
}

func dailyBackupLoop(ctx context.Context, store *db.Store, dataDir string, logger *slog.Logger) {
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		created, rel, err := store.EnsureDailyBackup(runCtx, dataDir, time.Now())
		if err != nil {
			logger.Warn("自动备份失败", "err", err, "file", rel)
			return
		}
		if created {
			logger.Info("自动备份完成", "file", rel)
		}
	}

	run()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

// envBool 读一个布尔环境变量（1/true/yes/on）。Docker 里用 environment 更顺手。
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
