package db

import (
	"context"
	"encoding/json"
)

// ExportFolder / ExportPage / ... 是导出文件里的行。
// 刻意不含 pages.html 与答题 IP：课件能重新生成，IP 不是学习数据。
type ExportFolder struct {
	ID       int64  `json:"id"`
	ParentID int64  `json:"parent_id"`
	Name     string `json:"name"`
	IsPublic *int   `json:"is_public"`
	Sort     int64  `json:"sort"`
	Source   string `json:"source"`
}

type ExportPage struct {
	ID        string `json:"id"`
	FolderID  int64  `json:"folder_id"`
	Filename  string `json:"filename"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Sort      int64  `json:"sort"`
	Source    string `json:"source"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type ExportCourseMeta struct {
	FolderID  int64  `json:"folder_id"`
	Mission   string `json:"mission"`
	Notes     string `json:"notes"`
	NotesBy   string `json:"notes_by"`
	UpdatedAt int64  `json:"updated_at"`
}

type ExportLearningRecord struct {
	ID        int64  `json:"id"`
	FolderID  int64  `json:"folder_id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

type ExportQuizAttempt struct {
	ID          int64    `json:"id"`
	PageID      string   `json:"page_id"`
	QID         string   `json:"qid"`
	Correct     bool     `json:"correct"`
	Answer      string   `json:"answer"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	AnswerIndex int      `json:"answer_index"`
	CreatedAt   int64    `json:"created_at"`
}

// Export 是后台「一键导出」的内容：课程状态、学习记录、答题记录、课件元数据。
type Export struct {
	Folders         []ExportFolder         `json:"folders"`
	CourseMeta      []ExportCourseMeta     `json:"course_meta"`
	LearningRecords []ExportLearningRecord `json:"learning_records"`
	QuizAttempts    []ExportQuizAttempt    `json:"quiz_attempts"`
	Pages           []ExportPage           `json:"pages"`
}

// ExportAll 一次性读出导出所需的全部数据。只读，单连接，不受并发写影响。
func (s *Store) ExportAll(ctx context.Context, q Querier) (*Export, error) {
	out := &Export{
		Folders:         []ExportFolder{},
		CourseMeta:      []ExportCourseMeta{},
		LearningRecords: []ExportLearningRecord{},
		QuizAttempts:    []ExportQuizAttempt{},
		Pages:           []ExportPage{},
	}

	rows, err := q.QueryContext(ctx, `SELECT id, parent_id, name, is_public, sort, source FROM folders ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f ExportFolder
		if err := rows.Scan(&f.ID, &f.ParentID, &f.Name, &f.IsPublic, &f.Sort, &f.Source); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out.Folders = append(out.Folders, f)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = q.QueryContext(ctx, `SELECT folder_id, mission, notes, notes_by, updated_at FROM course_meta ORDER BY folder_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m ExportCourseMeta
		if err := rows.Scan(&m.FolderID, &m.Mission, &m.Notes, &m.NotesBy, &m.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out.CourseMeta = append(out.CourseMeta, m)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = q.QueryContext(ctx, `SELECT id, folder_id, author, body, created_at FROM learning_records ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ExportLearningRecord
		if err := rows.Scan(&r.ID, &r.FolderID, &r.Author, &r.Body, &r.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out.LearningRecords = append(out.LearningRecords, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = q.QueryContext(ctx,
		`SELECT id, page_id, qid, correct, answer, question, options, answer_index, created_at
		 FROM quiz_attempts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a ExportQuizAttempt
		var correct int
		var rawOpts string
		if err := rows.Scan(&a.ID, &a.PageID, &a.QID, &correct, &a.Answer, &a.Question, &rawOpts, &a.AnswerIndex, &a.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		a.Correct = correct == 1
		a.Options = []string{}
		if rawOpts != "" {
			// 脏数据不该让整个导出失败：解析不出来就导出空选项。
			_ = json.Unmarshal([]byte(rawOpts), &a.Options)
		}
		out.QuizAttempts = append(out.QuizAttempts, a)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = q.QueryContext(ctx,
		`SELECT id, folder_id, filename, title, size, sha256, sort, source, created_at, updated_at
		 FROM pages ORDER BY folder_id, sort, filename`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p ExportPage
		if err := rows.Scan(&p.ID, &p.FolderID, &p.Filename, &p.Title, &p.Size,
			&p.SHA256, &p.Sort, &p.Source, &p.CreatedAt, &p.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out.Pages = append(out.Pages, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, rows.Err()
}
