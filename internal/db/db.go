package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Querier 让同一套 SQL 既能走 *sql.DB，也能走 *sql.Tx。
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrNotEmpty = errors.New("not empty")
)

// Store 是数据库句柄。连接池固定为 1，串行化消除 SQLITE_BUSY。
type Store struct {
	DB *sql.DB
}

// Open 打开数据库，并按文档设置连接级 PRAGMA。
func Open(path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return nil, err
	}

	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()

	sqlDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	return &Store{DB: sqlDB}, nil
}

func (s *Store) Close() error { return s.DB.Close() }

const schemaVersion = 7

type migration struct {
	version int
	stmts   []string
}

// migrations 必须按 version 升序排列。Migrate 只执行当前
// user_version 之后的版本，避免老库升级时重跑建表语句。
var migrations = []migration{
	{version: 1, stmts: []string{
		`CREATE TABLE folders (
			id        INTEGER PRIMARY KEY,
			parent_id INTEGER NOT NULL REFERENCES folders(id),
			name      TEXT    NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
			is_public INTEGER CHECK(is_public IN (0, 1)),
			sort      INTEGER NOT NULL DEFAULT 0,
			UNIQUE(parent_id, name)
		)`,
		`INSERT INTO folders(id, parent_id, name, is_public) VALUES (1, 1, '_root', 0)`,
		`CREATE TABLE pages (
			id         TEXT    PRIMARY KEY,
			folder_id  INTEGER NOT NULL REFERENCES folders(id),
			filename   TEXT    NOT NULL,
			title      TEXT    NOT NULL,
			html       BLOB    NOT NULL,
			body_text  TEXT    NOT NULL,
			size       INTEGER NOT NULL,
			sha256     TEXT    NOT NULL,
			sort       INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE UNIQUE INDEX idx_pages_folder_filename ON pages(folder_id, filename)`,
		`CREATE TABLE sessions (
			id         TEXT    PRIMARY KEY,
			created_at INTEGER NOT NULL,
			renewed_at INTEGER NOT NULL,
			pwd_fp     TEXT    NOT NULL,
			ip         TEXT    NOT NULL DEFAULT '',
			ua         TEXT    NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE site_pages (
			slug       TEXT    PRIMARY KEY,
			title      TEXT    NOT NULL,
			body       TEXT    NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		)`,
		`INSERT INTO site_pages(slug, title, body, updated_at) VALUES
			('home',  '首页', '这里存放我的学习课件。', 0),
			('about', '个人', '这里写自我介绍。', 0)`,
	}},
	{version: 2, stmts: []string{
		`CREATE TABLE mcp_tokens (
			id             TEXT    PRIMARY KEY,
			name           TEXT    NOT NULL,
			token_hash     TEXT    NOT NULL UNIQUE,
			prefix         TEXT    NOT NULL,
			scopes         TEXT    NOT NULL,
			root_folder_id INTEGER NOT NULL REFERENCES folders(id),
			created_at     INTEGER NOT NULL,
			last_used_at   INTEGER NOT NULL DEFAULT 0,
			expires_at     INTEGER NOT NULL,
			revoked_at     INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX idx_mcp_tokens_root_folder ON mcp_tokens(root_folder_id)`,
	}},
	{version: 3, stmts: []string{
		// source 记录最后写入者：admin 或 mcp。
		// 老数据全部算 admin，因为 MCP 通道是后加的。
		`ALTER TABLE pages ADD COLUMN source TEXT NOT NULL DEFAULT 'admin'`,
	}},
	{version: 4, stmts: []string{
		// 目录也记来源：mcp 建的目录才允许 AI 改可见性。
		`ALTER TABLE folders ADD COLUMN source TEXT NOT NULL DEFAULT 'admin'`,
	}},
	{version: 5, stmts: []string{
		// 答题记录：客户端只给题号和对错，题干/选项是快照，服务端存下来。
		// page_id 由服务端从 folder_id + filename 反查，不信客户端。
		`CREATE TABLE quiz_attempts (
			id           INTEGER PRIMARY KEY,
			page_id      TEXT    NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
			qid          TEXT    NOT NULL,
			correct      INTEGER NOT NULL CHECK(correct IN (0,1)),
			answer       TEXT    NOT NULL DEFAULT '',
			question     TEXT    NOT NULL DEFAULT '',
			options      TEXT    NOT NULL DEFAULT '',
			answer_index INTEGER NOT NULL DEFAULT -1,
			ip           TEXT    NOT NULL DEFAULT '',
			created_at   INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_quiz_page_qid ON quiz_attempts(page_id, qid, created_at DESC)`,
		`CREATE INDEX idx_quiz_created ON quiz_attempts(created_at)`,

		// 打开记录：同一天同一课件只记一条（UNIQUE），不含停留时长。
		`CREATE TABLE page_views (
			id        INTEGER PRIMARY KEY,
			page_id   TEXT    NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
			day       TEXT    NOT NULL,
			viewed_at INTEGER NOT NULL,
			UNIQUE(page_id, day)
		)`,

		// 读正文审计。原计划排在 v7，因为 get_lesson 属于 M2，跟着提前到 v5。
		`CREATE TABLE mcp_audit (
			id         INTEGER PRIMARY KEY,
			token_id   TEXT    NOT NULL,
			tool       TEXT    NOT NULL,
			page_id    TEXT    NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_audit_created ON mcp_audit(created_at)`,
	}},
	{version: 6, stmts: []string{
		// 课程状态挂在课程根上：mission 非空的文件夹才算课程根。
		// notes_by 记录说明最后由谁写（human / ai），FR-7 要求后台能显示「来源是 AI」，
		// 原设计只有 updated_at，判断不出作者，所以这里补一列。
		`CREATE TABLE course_meta (
			folder_id  INTEGER PRIMARY KEY REFERENCES folders(id) ON DELETE CASCADE,
			mission    TEXT    NOT NULL DEFAULT '',
			notes      TEXT    NOT NULL DEFAULT '',
			notes_by   TEXT    NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		)`,

		// 学习记录：只追加，绑定课程根。删文件夹时随外键级联删除。
		`CREATE TABLE learning_records (
			id         INTEGER PRIMARY KEY,
			folder_id  INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
			author     TEXT    NOT NULL CHECK(author IN ('human','ai')),
			body       TEXT    NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_lr_folder ON learning_records(folder_id, id DESC)`,
	}},
	{version: 7, stmts: []string{
		// 覆盖上传前把旧内容存一版，每份课件只留最近 3 版。
		// body_text 不存：回滚时用正文提取重新算，省一半体积。
		`CREATE TABLE page_revisions (
			id         INTEGER PRIMARY KEY,
			page_id    TEXT    NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
			title      TEXT    NOT NULL,
			html       BLOB    NOT NULL,
			size       INTEGER NOT NULL,
			sha256     TEXT    NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_rev_page ON page_revisions(page_id, id DESC)`,
	}},
}

// Migrate 按 PRAGMA user_version 执行迁移。整个迁移在单个事务内完成。
func (s *Store) Migrate(ctx context.Context) error {
	var version int
	if err := s.DB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("读取 user_version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("数据库版本 %d 高于程序支持的 %d，拒绝启动", version, schemaVersion)
	}
	if version == schemaVersion {
		return nil
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, m := range migrations {
		if m.version <= version {
			continue
		}
		for _, stmt := range m.stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("执行迁移 v%d: %w", m.version, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		return fmt.Errorf("写入 user_version: %w", err)
	}
	return tx.Commit()
}

// IsUniqueViolation 兼容 modernc/sqlite 的错误文本。
func IsUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func boolToIntPtr(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}
