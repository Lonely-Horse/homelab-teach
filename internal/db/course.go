package db

import (
	"context"
	"database/sql"
	"errors"
)

// CourseMeta 是一个文件夹的课程状态。mission 非空才算「课程根」。
// NotesBy 记录说明最后由谁写（human / ai）：FR-7 要求后台能标出「来源是 AI」。
type CourseMeta struct {
	FolderID  int64
	Mission   string
	Notes     string
	NotesBy   string
	UpdatedAt int64
}

// LearningRecord 是一条学习记录。只追加，不改不删。
type LearningRecord struct {
	ID        int64
	FolderID  int64
	Author    string // human / ai
	Body      string
	CreatedAt int64
}

// OpenedPage 是「上次学到哪」需要的字段。
type OpenedPage struct {
	PageID   string
	FolderID int64
	Filename string
	Title    string
	ViewedAt int64
}

const (
	AuthorHuman = "human"
	AuthorAI    = "ai"
)

func (s *Store) CourseMeta(ctx context.Context, q Querier, folderID int64) (*CourseMeta, error) {
	var m CourseMeta
	err := q.QueryRowContext(ctx,
		`SELECT folder_id, mission, notes, notes_by, updated_at FROM course_meta WHERE folder_id = ?`,
		folderID).Scan(&m.FolderID, &m.Mission, &m.Notes, &m.NotesBy, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// SaveCourseMeta 是人写接口用的：mission 和 notes 一起落库，来源记 human。
// mission 传空表示「这不再是课程根」，行保留（notes 可能还有内容）。
func (s *Store) SaveCourseMeta(ctx context.Context, q Querier, folderID int64, mission, notes string, now int64) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO course_meta(folder_id, mission, notes, notes_by, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(folder_id) DO UPDATE SET
		   mission    = excluded.mission,
		   notes      = excluded.notes,
		   notes_by   = excluded.notes_by,
		   updated_at = excluded.updated_at`,
		folderID, mission, notes, AuthorHuman, now)
	return err
}

// SaveCourseNotes 是 AI 写说明用的：只动 notes，mission 原样保留。
// 没有行就返回 ErrNotFound —— AI 不允许凭空把某个目录变成课程根。
func (s *Store) SaveCourseNotes(ctx context.Context, q Querier, folderID int64, notes, by string, now int64) error {
	res, err := q.ExecContext(ctx,
		`UPDATE course_meta SET notes = ?, notes_by = ?, updated_at = ? WHERE folder_id = ?`,
		notes, by, now, folderID)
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

// CourseRootFor 从 folderID 往上找第一个 mission 非空的文件夹（含自身）。
// 找不到返回 ErrNotFound：调用方据此判断「这个目录还不属于任何课程」。
func (s *Store) CourseRootFor(ctx context.Context, q Querier, folderID int64) (*Folder, error) {
	const up = `WITH RECURSIVE up(id, parent_id, depth) AS (
		SELECT id, parent_id, 0 FROM folders WHERE id = ?
		UNION ALL
		SELECT f.id, f.parent_id, u.depth + 1
		FROM folders f JOIN up u ON f.id = u.parent_id
		WHERE u.depth < 64
	)
	SELECT u.id FROM up u JOIN course_meta c ON c.folder_id = u.id
	WHERE c.mission <> ''
	ORDER BY u.depth ASC LIMIT 1`

	var id int64
	err := q.QueryRowContext(ctx, up, folderID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.Folder(ctx, q, id)
}

// HasCourseRootAncestor 判断 folderID 的祖先里是否已经有课程根。
// v1 禁止课程根嵌套（REQUIREMENTS §12），写 mission 前用它挡住。
func (s *Store) HasCourseRootAncestor(ctx context.Context, q Querier, folderID int64) (bool, error) {
	const up = `WITH RECURSIVE up(id, parent_id, depth) AS (
		SELECT id, parent_id, 0 FROM folders WHERE id = ?
		UNION ALL
		SELECT f.id, f.parent_id, u.depth + 1
		FROM folders f JOIN up u ON f.id = u.parent_id
		WHERE u.depth < 64
	)
	SELECT COUNT(*) FROM up u JOIN course_meta c ON c.folder_id = u.id
	WHERE u.depth > 0 AND c.mission <> ''`

	var n int
	if err := q.QueryRowContext(ctx, up, folderID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) InsertLearningRecord(ctx context.Context, q Querier, folderID int64, author, body string, now int64) (int64, error) {
	res, err := q.ExecContext(ctx,
		`INSERT INTO learning_records(folder_id, author, body, created_at) VALUES (?, ?, ?, ?)`,
		folderID, author, body, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LearningRecords 按时间倒序返回最近 limit 条。
func (s *Store) LearningRecords(ctx context.Context, q Querier, folderID int64, limit int) ([]LearningRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := q.QueryContext(ctx,
		`SELECT id, folder_id, author, body, created_at FROM learning_records
		 WHERE folder_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`,
		folderID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LearningRecord, 0, limit)
	for rows.Next() {
		var r LearningRecord
		if err := rows.Scan(&r.ID, &r.FolderID, &r.Author, &r.Body, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LearningRecordCount 返回某个目录自己的记录数（不含子树）。
func (s *Store) LearningRecordCount(ctx context.Context, q Querier, folderID int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM learning_records WHERE folder_id = ?`, folderID).Scan(&n)
	return n, err
}

// LearningRecordCounts 返回每个文件夹自己的记录数（不含子树）。
// 后台树的「将同时删除 N 条学习记录」由调用方按子树累加。
func (s *Store) LearningRecordCounts(ctx context.Context, q Querier) (map[int64]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT folder_id, COUNT(*) FROM learning_records GROUP BY folder_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64]int)
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// LearningRecordCountInSubtree 统计目录及其后代的记录数，删除前给二次确认用。
func (s *Store) LearningRecordCountInSubtree(ctx context.Context, q Querier, folderID int64) (int, error) {
	const tree = `WITH RECURSIVE tree(id, depth) AS (
		SELECT id, 0 FROM folders WHERE id = ?
		UNION ALL
		SELECT f.id, t.depth + 1 FROM folders f JOIN tree t ON f.parent_id = t.id AND f.id <> t.id
		WHERE t.depth < 64
	)`
	var n int
	err := q.QueryRowContext(ctx,
		tree+` SELECT COUNT(*) FROM learning_records r JOIN tree t ON r.folder_id = t.id`, folderID).Scan(&n)
	return n, err
}

// LastOpenedInSubtree 返回目录子树内最近一条打开记录。
// 只给后台 UI 用：打开记录按需求 §7 不对 MCP 暴露。
func (s *Store) LastOpenedInSubtree(ctx context.Context, q Querier, folderID int64) (*OpenedPage, error) {
	const tree = `WITH RECURSIVE tree(id, depth) AS (
		SELECT id, 0 FROM folders WHERE id = ?
		UNION ALL
		SELECT f.id, t.depth + 1 FROM folders f JOIN tree t ON f.parent_id = t.id AND f.id <> t.id
		WHERE t.depth < 64
	)
	SELECT p.id, p.folder_id, p.filename, p.title, v.viewed_at
	FROM page_views v
	JOIN pages p ON p.id = v.page_id
	JOIN tree t ON p.folder_id = t.id
	ORDER BY v.viewed_at DESC, v.id DESC
	LIMIT 1`

	var o OpenedPage
	err := q.QueryRowContext(ctx, tree, folderID).
		Scan(&o.PageID, &o.FolderID, &o.Filename, &o.Title, &o.ViewedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// CourseRoots 返回所有课程根（mission 非空的目录），按目录排序。
// 个人页用它一次拿到所有课程，不用按目录一个个查。
func (s *Store) CourseRoots(ctx context.Context, q Querier) ([]CourseMeta, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT c.folder_id, c.mission, c.notes, c.notes_by, c.updated_at
		 FROM course_meta c JOIN folders f ON f.id = c.folder_id
		 WHERE c.mission <> ''
		 ORDER BY f.sort ASC, f.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CourseMeta
	for rows.Next() {
		var m CourseMeta
		if err := rows.Scan(&m.FolderID, &m.Mission, &m.Notes, &m.NotesBy, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// LatestLearningRecord 返回某个目录最新一条记录，个人页的卡片上用它做摘要。
func (s *Store) LatestLearningRecord(ctx context.Context, q Querier, folderID int64) (*LearningRecord, error) {
	var r LearningRecord
	err := q.QueryRowContext(ctx,
		`SELECT id, folder_id, author, body, created_at FROM learning_records
		 WHERE folder_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, folderID).
		Scan(&r.ID, &r.FolderID, &r.Author, &r.Body, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}
