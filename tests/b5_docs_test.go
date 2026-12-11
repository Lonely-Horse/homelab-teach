package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", rel))
	if err != nil {
		t.Fatalf("读取 %s: %v", rel, err)
	}
	return string(b)
}

// lineContaining 返回第一个包含 marker 的行；找不到即失败。
// B5 断言全部按内容定位，不依赖 README/代码的行号。
func lineContaining(t *testing.T, where, text, marker string) string {
	t.Helper()
	for _, ln := range strings.Split(text, "\n") {
		if strings.Contains(ln, marker) {
			return ln
		}
	}
	t.Fatalf("%s 中找不到含 %q 的行", where, marker)
	return ""
}

// linesContaining 返回所有包含 marker 的行。
func linesContaining(text, marker string) []string {
	var out []string
	for _, ln := range strings.Split(text, "\n") {
		if strings.Contains(ln, marker) {
			out = append(out, ln)
		}
	}
	return out
}

func mustContain(t *testing.T, where, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Fatalf("%s 应包含 %q，实际：%q", where, want, got)
		}
	}
}

func mustNotContain(t *testing.T, where, got string, unwanted ...string) {
	t.Helper()
	for _, no := range unwanted {
		if strings.Contains(got, no) {
			t.Fatalf("%s 不应包含 %q，实际：%q", where, no, got)
		}
	}
}

// findBlock 从包含 signature 的行开始截取 span 行，作为该函数/工具定义的上下文块。
func findBlock(t *testing.T, where, text, signature string, span int) string {
	t.Helper()
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		if strings.Contains(ln, signature) {
			end := i + span
			if end > len(lines) {
				end = len(lines)
			}
			return strings.Join(lines[i:end], "\n")
		}
	}
	t.Fatalf("%s 中找不到 %q", where, signature)
	return ""
}

// T6（B5 文档对齐）：README 五处表述（登录限流 1200、scopes 七个、版本回滚、
// 自动备份、XFF 信任前提）与代码证据逐条对上；全部按内容定位，不硬编码行号。
func TestT6_B5DocumentationAlignment(t *testing.T) {
	readme := readRepoFile(t, "README.md")
	scopes := []string{
		"folders:read", "folders:create", "folders:write",
		"lessons:read", "lessons:write", "lessons:manage", "lessons:content",
	}

	// B5-1 README 登录限流 ← internal/auth/ratelimit.go globalLimit = 1200
	loginLine := lineContaining(t, "README.md", readme, "登录限流：单 IP 连续失败 5 次锁 15 分钟")
	mustContain(t, "README.md 登录限流行", loginLine, "全局 1200 次/分钟")
	mustNotContain(t, "README.md", readme, "全局 60 次/分钟")
	mustContain(t, "internal/auth/ratelimit.go", readRepoFile(t, "internal/auth/ratelimit.go"), "globalLimit", "1200")

	// B5-2 README scopes 七个 ← internal/auth/mcp.go ValidMCPScopes / AllMCPScopes（7 项）
	scopeLines := linesContaining(readme, "`scopes` 七个")
	if len(scopeLines) < 2 {
		t.Fatalf("README.md 含「`scopes` 七个」的行数 = %d，期望 >= 2（§5.6 与 §11 各一处）", len(scopeLines))
	}
	for i, ln := range scopeLines {
		mustContain(t, "README.md scopes 七个", ln, append([]string{"七个"}, scopes...)...)
		if strings.Contains(ln, "六个") {
			t.Fatalf("README.md 第 %d 处 scopes 行仍写「六个」：%q", i+1, ln)
		}
	}
	mustNotContain(t, "README.md", readme, "`scopes` 六个")
	authMCP := readRepoFile(t, "internal/auth/mcp.go")
	mustContain(t, "internal/auth/mcp.go ValidMCPScopes",
		findBlock(t, "internal/auth/mcp.go", authMCP, "var ValidMCPScopes", 9), scopes...)
	mustContain(t, "internal/auth/mcp.go AllMCPScopes",
		findBlock(t, "internal/auth/mcp.go", authMCP, "func AllMCPScopes", 6), scopes...)

	// B5-3 README 版本回滚 ← admin_pages.go maxRevisionsPerPage=3 / revisions.go / web/admin.js
	versionLine := lineContaining(t, "README.md", readme, "覆盖上传保留最近 3 个旧版本")
	mustContain(t, "README.md 版本回滚行", versionLine, "最近 3 个旧版本", "回滚")
	mustNotContain(t, "README.md", readme, "没有版本历史")
	mustContain(t, "internal/server/admin_pages.go",
		readRepoFile(t, "internal/server/admin_pages.go"), "maxRevisionsPerPage = 3")
	mustContain(t, "internal/server/revisions.go",
		readRepoFile(t, "internal/server/revisions.go"), "handleRestoreRevision", "SnapshotPage")
	mustContain(t, "web/admin.js 版本面板",
		findBlock(t, "web/admin.js", readRepoFile(t, "web/admin.js"), "async function showRevisions", 55),
		"showRevisions", "restoreRevision", "回滚")

	// B5-4 README 自动备份 ← internal/db/backup.go / main.go dailyBackupLoop
	backupLine := lineContaining(t, "README.md", readme, "自动备份每天一份")
	mustContain(t, "README.md 自动备份行", backupLine, "自动备份每天一份", "保留 7 天")
	mustNotContain(t, "README.md", readme, "没有定时备份")
	mustContain(t, "internal/db/backup.go", readRepoFile(t, "internal/db/backup.go"),
		"AutoBackupKeep", "7 * 24 * time.Hour", "EnsureDailyBackup", "0o600")
	mustContain(t, "main.go dailyBackupLoop",
		findBlock(t, "main.go", readRepoFile(t, "main.go"), "func dailyBackupLoop", 30),
		"dailyBackupLoop", "EnsureDailyBackup", "time.NewTicker(time.Hour)")

	// B5-5 mcp_tools.go ensure_folder 描述 ← mcp.go intPtr(0) / mcp_tokens.go is_public=0
	ensureBlock := findBlock(t, "internal/server/mcp_tools.go",
		readRepoFile(t, "internal/server/mcp_tools.go"), `Name:        "ensure_folder"`, 5)
	mustContain(t, "internal/server/mcp_tools.go ensure_folder", ensureBlock,
		"explicitly private (is_public=0)", "regardless of parent visibility")
	mustNotContain(t, "internal/server/mcp_tools.go ensure_folder", ensureBlock, "inherit visibility")
	mustContain(t, "internal/server/mcp.go ensureFolders",
		lineContaining(t, "internal/server/mcp.go", readRepoFile(t, "internal/server/mcp.go"),
			"db.SourceMCP, intPtr(0))"),
		"ensureFolders", "intPtr(0)")
	mustContain(t, "internal/db/mcp_tokens.go 建私有目录",
		lineContaining(t, "internal/db/mcp_tokens.go", readRepoFile(t, "internal/db/mcp_tokens.go"),
			"INSERT INTO folders(parent_id, name, is_public"),
		"is_public", "0, 0")

	// B5-6 README §11 XFF 信任前提（R5/R6 补丁追加）
	xffLine := lineContaining(t, "README.md", readme, "X-Forwarded-For` 末段")
	mustContain(t, "README.md XFF 信任前提", xffLine,
		"反代", "$proxy_add_x_forwarded_for", "CDN")
}
