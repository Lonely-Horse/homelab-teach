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
	// 模拟升级前的库：去掉 v2 之后所有迁移的产物。
	for _, stmt := range []string{
		`DROP TABLE mcp_tokens`,
		`ALTER TABLE pages DROP COLUMN source`,
		`ALTER TABLE folders DROP COLUMN source`,
	} {
		if _, err := store.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	dropLaterTables(t, store)
	if _, err := store.DB.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v1 -> v7 迁移失败: %v", err)
	}

	var version int
	if err := store.DB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("user_version = %d, want 7", version)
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
func TestMigrateV2ToCurrent(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	// 模拟 v2：去掉两个 source 列和 v5/v6 的表，把版本退回去。
	if _, err := store.DB.Exec(`ALTER TABLE pages DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`ALTER TABLE folders DROP COLUMN source`); err != nil {
		t.Fatal(err)
	}
	dropLaterTables(t, store)
	if _, err := store.DB.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v2 -> v7 迁移失败: %v", err)
	}
	if !hasColumn(t, store, "pages", "source") {
		t.Fatal("pages.source missing after v2 -> v6")
	}
	if !hasColumn(t, store, "folders", "source") {
		t.Fatal("folders.source missing after v2 -> v6")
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
func TestMigrateV3ToCurrent(t *testing.T) {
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
	dropLaterTables(t, store)
	if _, err := store.DB.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v3 -> v7 迁移失败: %v", err)
	}
	if !hasColumn(t, store, "folders", "source") {
		t.Fatal("folders.source missing after v3 -> v6")
	}
	var source string
	if err := store.DB.QueryRow(`SELECT source FROM folders WHERE id = 1`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != "admin" {
		t.Fatalf("v3 folder source = %q, want admin", source)
	}
}

// v5 老库（M2 状态）补 v6/v7 的表，已有数据不动。
func TestMigrateV5ToCurrent(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`DROP TABLE learning_records`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`DROP TABLE course_meta`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`DROP TABLE page_revisions`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(
		`INSERT INTO pages(id, folder_id, filename, title, html, body_text, size, sha256, sort, created_at, updated_at)
		 VALUES ('keepme', 1, 'a.html', 'a', x'00', '', 1, 'sha', 0, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}

	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("v5 -> v7 迁移失败: %v", err)
	}
	var version int
	if err := store.DB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("user_version = %d, want 7", version)
	}
	if !hasTable(t, store, "course_meta") || !hasTable(t, store, "learning_records") {
		t.Fatal("v6 tables missing after v5 -> v7")
	}
	if !hasTable(t, store, "page_revisions") {
		t.Fatal("v7 table missing after v5 -> v7")
	}
	var n int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM pages WHERE id = 'keepme'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("existing page lost during v5 -> v7")
	}
}

// 删文件夹必须连学习记录一起删（外键级联），否则记录会变成孤儿。
func TestLearningRecordsCascadeOnFolderDelete(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	parent, err := store.FindOrCreatePrivateFolder(t.Context(), 1, "数构")
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.FindOrCreatePrivateFolder(t.Context(), parent.ID, "第1章")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertLearningRecord(t.Context(), store.DB, child.ID, db.AuthorHuman, "子目录的笔记", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertLearningRecord(t.Context(), store.DB, parent.ID, db.AuthorAI, "根目录的笔记", 2); err != nil {
		t.Fatal(err)
	}
	if n, err := store.LearningRecordCountInSubtree(t.Context(), store.DB, parent.ID); err != nil || n != 2 {
		t.Fatalf("subtree records = %d, %v; want 2", n, err)
	}
	if _, _, err := store.DeleteFolderTree(t.Context(), parent.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM learning_records`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("learning_records = %d after folder delete, want 0", n)
	}
}

// dropLaterTables 去掉 v5/v6 建的表，用来模拟更早版本的库。
func dropLaterTables(t *testing.T, store *db.Store) {
	t.Helper()
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS quiz_attempts`,
		`DROP TABLE IF EXISTS page_views`,
		`DROP TABLE IF EXISTS mcp_audit`,
		`DROP TABLE IF EXISTS learning_records`,
		`DROP TABLE IF EXISTS course_meta`,
		`DROP TABLE IF EXISTS page_revisions`,
	} {
		if _, err := store.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func hasTable(t *testing.T, store *db.Store, table string) bool {
	t.Helper()
	var n int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name = ?`, table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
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
