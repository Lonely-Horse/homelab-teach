package db

import (
	"context"
	"encoding/json"
)

// QuizAttempt 是一条答题记录。题干/选项是作答当时的快照，
// 课件后来改动不影响历史。
type QuizAttempt struct {
	ID          int64
	PageID      string
	QID         string
	Correct     bool
	Answer      string
	Question    string
	Options     []string
	AnswerIndex int
	IP          string
	CreatedAt   int64
}

// MistakeItem 是错题聚合的一行：按「课件 + 题」聚合，状态取最近一次作答。
type MistakeItem struct {
	PageID      string   `json:"page_id"`
	FolderID    int64    `json:"folder_id"`
	Filename    string   `json:"filename"`
	Title       string   `json:"title"`
	QID         string   `json:"qid"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	AnswerIndex int      `json:"answer_index"`
	Attempts    int      `json:"attempts"`
	Wrongs      int      `json:"wrongs"`
	LastAt      int64    `json:"last_at"`
}

func (s *Store) InsertQuizAttempt(ctx context.Context, q Querier, a *QuizAttempt) error {
	// 客户端没带题干时，沿用该题上一次的题干快照：错题列表只显示最近一次的
	// 题干，一条空题干的记录会把整道题的显示刷成空白。
	if a.Question == "" {
		var prevQ, prevOpts string
		var prevIdx int
		err := q.QueryRowContext(ctx,
			`SELECT question, options, answer_index FROM quiz_attempts
			 WHERE page_id = ? AND qid = ? AND question <> ''
			 ORDER BY created_at DESC, id DESC LIMIT 1`,
			a.PageID, a.QID).Scan(&prevQ, &prevOpts, &prevIdx)
		if err == nil {
			a.Question = prevQ
			// 只有这次也没带选项，才整套沿用上一次的快照；带了选项就以它的下标为准，
			// 否则会把上一次的下标套到这次的选项上，答案高亮会指错项。
			if len(a.Options) == 0 {
				a.AnswerIndex = prevIdx
				if prevOpts != "" && prevOpts != "[]" {
					// 解析失败就当没有选项；不能因为一段脏 JSON 拒收整条记录。
					_ = json.Unmarshal([]byte(prevOpts), &a.Options)
				}
			}
		}
	}

	opts := "[]"
	if len(a.Options) > 0 {
		raw, err := json.Marshal(a.Options)
		if err != nil {
			return err
		}
		opts = string(raw)
	}
	correct := 0
	if a.Correct {
		correct = 1
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO quiz_attempts(page_id, qid, correct, answer, question, options, answer_index, ip, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.PageID, a.QID, correct, a.Answer, a.Question, opts, a.AnswerIndex, a.IP, a.CreatedAt)
	return err
}

// 子树 CTE 与 pages.go 的写法保持一致，避免两处递归口径不同。
const subtreeCTE = `WITH RECURSIVE tree(id, depth) AS (
	SELECT id, 0 FROM folders WHERE id = ?
	UNION ALL
	SELECT f.id, t.depth + 1 FROM folders f JOIN tree t ON f.parent_id = t.id AND f.id <> t.id
	WHERE t.depth < 64
)`

// 聚合口径：最近一次答错才算「待重做」；错过次数多的优先，其次距上次作答久的优先。
// 注意开头是逗号：它要拼在 subtreeCTE 的 WITH 列表后面，不能另起一个 WITH。
const mistakesSelect = `, ranked AS (
	SELECT page_id, qid, correct, question, options, answer_index, created_at, id,
	       ROW_NUMBER() OVER (
	         PARTITION BY page_id, qid
	         ORDER BY created_at DESC, id DESC
	       ) AS rn
	FROM quiz_attempts
	WHERE page_id IN (SELECT id FROM pages WHERE folder_id IN (SELECT id FROM tree))
), agg AS (
	SELECT page_id, qid,
	       COUNT(*)         AS attempts,
	       SUM(1 - correct) AS wrongs,
	       MAX(created_at)  AS last_at
	FROM quiz_attempts
	WHERE page_id IN (SELECT id FROM pages WHERE folder_id IN (SELECT id FROM tree))
	GROUP BY page_id, qid
)
SELECT a.page_id, a.qid, a.attempts, a.wrongs, a.last_at,
       p.folder_id, p.filename, p.title,
       r.question, r.options, r.answer_index
FROM agg a
JOIN ranked r ON r.page_id = a.page_id AND r.qid = a.qid AND r.rn = 1
JOIN pages  p ON p.id = a.page_id
WHERE r.correct = 0
ORDER BY a.wrongs DESC, a.last_at ASC
LIMIT ?`

// MistakesInFolder 返回某个文件夹子树内的待重做错题。
// folderID 可以是 token 根，也可以是它下面的某个目录。
func (s *Store) MistakesInFolder(ctx context.Context, q Querier, folderID int64, limit int) ([]MistakeItem, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := q.QueryContext(ctx, subtreeCTE+mistakesSelect, folderID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMistakes(rows)
}

// MistakesForPage 返回单份课件的待重做错题，供工具栏提示使用。
func (s *Store) MistakesForPage(ctx context.Context, q Querier, pageID string) ([]MistakeItem, error) {
	rows, err := q.QueryContext(ctx,
		`WITH ranked AS (
			SELECT page_id, qid, correct, question, options, answer_index, created_at, id,
			       ROW_NUMBER() OVER (
			         PARTITION BY page_id, qid
			         ORDER BY created_at DESC, id DESC
			       ) AS rn
			FROM quiz_attempts WHERE page_id = ?
		), agg AS (
			SELECT page_id, qid,
			       COUNT(*)         AS attempts,
			       SUM(1 - correct) AS wrongs,
			       MAX(created_at)  AS last_at
			FROM quiz_attempts WHERE page_id = ?
			GROUP BY page_id, qid
		)
		SELECT a.page_id, a.qid, a.attempts, a.wrongs, a.last_at,
		       p.folder_id, p.filename, p.title,
		       r.question, r.options, r.answer_index
		FROM agg a
		JOIN ranked r ON r.page_id = a.page_id AND r.qid = a.qid AND r.rn = 1
		JOIN pages  p ON p.id = a.page_id
		WHERE r.correct = 0
		ORDER BY a.wrongs DESC, a.last_at ASC`,
		pageID, pageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMistakes(rows)
}

func scanMistakes(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]MistakeItem, error) {
	var out []MistakeItem
	for rows.Next() {
		var it MistakeItem
		var rawOpts string
		if err := rows.Scan(&it.PageID, &it.QID, &it.Attempts, &it.Wrongs, &it.LastAt,
			&it.FolderID, &it.Filename, &it.Title,
			&it.Question, &rawOpts, &it.AnswerIndex); err != nil {
			return nil, err
		}
		if rawOpts != "" {
			// 解析失败就当没有选项：展示层不能因为一条脏数据整页报错。
			_ = json.Unmarshal([]byte(rawOpts), &it.Options)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
