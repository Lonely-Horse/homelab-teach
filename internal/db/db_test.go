package db_test

import (
	"path/filepath"
	"testing"

	"homelab-teach/internal/db"
)

// 老库升级路径：user_version=1 时只应执行 v2 的 mcp_tokens 建表，
// 不能重跑 v1 的 CREATE TABLE（会直接报 already exists）。
func TestMigrateFromV1(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	// 模拟升级前的库：去掉 v2/v3 的产物。
	if _, err := store.DB.Exec(`DROP TABLE mcp_tokens`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`ALTER TABLE pages DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`ALTER TABLE folders DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v1 -> v4 迁移失败: %v", err)
	}

	var version int
	if err := store.DB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 4 {
		t.Fatalf("user_version = %d, want 4", version)
	}
	var n int
	if err := store.DB.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='mcp_tokens'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("mcp_tokens table missing after migration")
	}
	if err := store.DB.QueryRow(`SELECT count(*) FROM folders`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("folders = %d, want 1（v1 不应被重跑）", n)
	}
	if !hasColumn(t, store, "pages", "source") {
		t.Fatal("pages.source missing after migration")
	}
	if !hasColumn(t, store, "folders", "source") {
		t.Fatal("folders.source missing after migration")
	}
}

// v2 老库补 source 列，老课件和老目录默认算 admin。
func TestMigrateV2ToV4(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	// 模拟 v2：去掉两个 source 列并把版本退回去。
	if _, err := store.DB.Exec(`ALTER TABLE pages DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`ALTER TABLE folders DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v2 -> v4 迁移失败: %v", err)
	}
	if !hasColumn(t, store, "pages", "source") {
		t.Fatal("pages.source missing after v2 -> v4")
	}
	if !hasColumn(t, store, "folders", "source") {
		t.Fatal("folders.source missing after v2 -> v4")
	}
	if _, err := store.DB.Exec(
		`INSERT INTO pages(id, folder_id, filename, title, html, body_text, size, sha256, sort, created_at, updated_at)
		 VALUES ('p1', 1, 'x.html', 'x', x'00', '', 1, 'sha', 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	var source string
	if err := store.DB.QueryRow(`SELECT source FROM pages WHERE id = 'p1'`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != "admin" {
		t.Fatalf("old row source = %q, want admin", source)
	}
	var folderSource string
	if err := store.DB.QueryRow(`SELECT source FROM folders WHERE id = 1`).Scan(&folderSource); err != nil {
		t.Fatal(err)
	}
	if folderSource != "admin" {
		t.Fatalf("old folder source = %q, want admin", folderSource)
	}
}

// v3 老库（只有 pages.source）补 folders.source。
func TestMigrateV3ToV4(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`ALTER TABLE folders DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v3 -> v4 迁移失败: %v", err)
	}
	if !hasColumn(t, store, "folders", "source") {
		t.Fatal("folders.source missing after v3 -> v4")
	}
	var source string
	if err := store.DB.QueryRow(`SELECT source FROM folders WHERE id = 1`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != "admin" {
		t.Fatalf("v3 folder source = %q, want admin", source)
	}
}

func hasColumn(t *testing.T, store *db.Store, table, column string) bool {
	t.Helper()
	rows, err := store.DB.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if name == column {
			return true
		}
	}
	return false
}
