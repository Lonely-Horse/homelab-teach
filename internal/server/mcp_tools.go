package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	sdkAuth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab-teach/internal/content"
	"homelab-teach/internal/db"
)

type listFoldersInput struct {
	Path string `json:"path,omitempty" jsonschema:"folder path relative to the token root; empty means the token root"`
}

type folderInfo struct {
	ID              int64  `json:"id"`
	ParentID        int64  `json:"parent_id"`
	Name            string `json:"name"`
	Path            string `json:"path"`
	Depth           int    `json:"depth"`
	ChildCount      int    `json:"child_count"`
	IsPublic        *int   `json:"is_public"`
	EffectivePublic bool   `json:"effective_public"`
	LessonCount     int    `json:"lesson_count"`
}

type listFoldersOutput struct {
	RootFolderID int64        `json:"root_folder_id"`
	Folders      []folderInfo `json:"folders"`
}

type ensureFolderInput struct {
	Path string `json:"path" jsonschema:"folder path relative to the token root, for example 数据结构/第3章"`
}

type ensureFolderOutput struct {
	ID      int64    `json:"id"`
	Path    string   `json:"path"`
	Created []string `json:"created,omitempty"`
}

type uploadLessonInput struct {
	FolderPath string `json:"folder_path" jsonschema:"existing folder path relative to the token root; reuse a path from list_folders; empty means the token root"`
	Filename   string `json:"filename" jsonschema:"HTML filename ending in .html or .htm"`
	HTML       string `json:"html" jsonschema:"complete HTML document, including <!doctype html> or <html>"`
	Lesson     int    `json:"lesson,omitempty" jsonschema:"optional lesson number; sort is set to lesson*1000"`
}

type uploadLessonFile struct {
	Filename string `json:"filename" jsonschema:"HTML filename ending in .html or .htm"`
	HTML     string `json:"html" jsonschema:"complete HTML document, including <!doctype html> or <html>"`
	Lesson   int    `json:"lesson,omitempty" jsonschema:"optional lesson number; sort is set to lesson*1000"`
}

type uploadLessonsInput struct {
	FolderPath string             `json:"folder_path" jsonschema:"existing or creatable folder path relative to the token root; empty means the token root; all files go into this one folder"`
	Files      []uploadLessonFile `json:"files" jsonschema:"1-50 files, written in a single transaction: either every file lands or none does"`
}

type uploadedFileInfo struct {
	Filename string `json:"filename"`
	PageID   string `json:"page_id"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Sort     int64  `json:"sort"`
}

type uploadLessonsOutput struct {
	Status          string             `json:"status"`
	FolderID        int64              `json:"folder_id"`
	FolderPath      string             `json:"folder_path"`
	EffectivePublic bool               `json:"effective_public"`
	CreatedFolders  []string           `json:"created_folders,omitempty"`
	Files           []uploadedFileInfo `json:"files"`
}

type uploadLessonOutput struct {
	Status           string   `json:"status"`
	PageID           string   `json:"page_id"`
	FolderID         int64    `json:"folder_id"`
	FolderPath       string   `json:"folder_path"`
	Filename         string   `json:"filename"`
	Title            string   `json:"title"`
	Size             int64    `json:"size"`
	SHA256           string   `json:"sha256"`
	Sort             int64    `json:"sort"`
	EffectivePublic  bool     `json:"effective_public"`
	URL              string   `json:"url"`
	CreatedFolders   []string `json:"created_folders,omitempty"`
	ExistingFilename string   `json:"existing_filename,omitempty"`
}

type listLessonsInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
}

type lessonInfo struct {
	ID        string `json:"id"`
	Filename  string `json:"filename"`
	Title     string `json:"title"`
	Source    string `json:"source"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Sort      int64  `json:"sort"`
	UpdatedAt int64  `json:"updated_at"`
	URL       string `json:"url"`
}

type listLessonsOutput struct {
	FolderID        int64        `json:"folder_id"`
	FolderPath      string       `json:"folder_path"`
	EffectivePublic bool         `json:"effective_public"`
	Lessons         []lessonInfo `json:"lessons"`
}

type deleteLessonInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Filename   string `json:"filename" jsonschema:"HTML filename to delete; site-root tokens can delete any lesson, folder-scoped tokens only source=mcp"`
}

type deleteLessonOutput struct {
	Status     string `json:"status"`
	ArchivedTo string `json:"archived_to,omitempty"`
	PageID     string `json:"page_id"`
	FolderPath string `json:"folder_path"`
	Filename   string `json:"filename"`
}

type renameLessonInput struct {
	FolderPath  string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Filename    string `json:"filename" jsonschema:"current HTML filename; site-root tokens can rename any lesson, folder-scoped tokens only source=mcp"`
	NewFilename string `json:"new_filename" jsonschema:"new HTML filename ending in .html or .htm; must not already exist in the same folder"`
}

type renameLessonOutput struct {
	Status      string `json:"status"`
	PageID      string `json:"page_id"`
	FolderPath  string `json:"folder_path"`
	OldFilename string `json:"old_filename"`
	Filename    string `json:"filename"`
	URL         string `json:"url"`
}

type moveLessonInput struct {
	FolderPath   string `json:"folder_path" jsonschema:"current folder path relative to the token root; empty means the token root"`
	Filename     string `json:"filename" jsonschema:"HTML filename; site-root tokens can move any lesson, folder-scoped tokens only source=mcp"`
	ToFolderPath string `json:"to_folder_path" jsonschema:"destination folder path relative to the token root; missing folders are created when the token has folders:create"`
}

type moveLessonOutput struct {
	Status          string   `json:"status"`
	PageID          string   `json:"page_id"`
	Filename        string   `json:"filename"`
	FromFolderPath  string   `json:"from_folder_path"`
	ToFolderPath    string   `json:"to_folder_path"`
	EffectivePublic bool     `json:"effective_public"`
	CreatedFolders  []string `json:"created_folders,omitempty"`
	URL             string   `json:"url"`
}

type searchLessonsInput struct {
	Query string `json:"query" jsonschema:"case-insensitive substring matched against filename, title and body text; body text is used for matching but never returned"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum results, 1-100; defaults to 50"`
}

type searchedLesson struct {
	PageID     string `json:"page_id"`
	FolderID   int64  `json:"folder_id"`
	FolderPath string `json:"folder_path"`
	Filename   string `json:"filename"`
	Title      string `json:"title"`
	Source     string `json:"source"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	UpdatedAt  int64  `json:"updated_at"`
	URL        string `json:"url"`
}

type searchLessonsOutput struct {
	Query   string           `json:"query"`
	Count   int              `json:"count"`
	Lessons []searchedLesson `json:"lessons"`
}

type getLessonInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Filename   string `json:"filename" jsonschema:"HTML filename of the lesson"`
}

type getLessonOutput struct {
	PageID    string `json:"page_id"`
	FolderID  int64  `json:"folder_id"`
	Filename  string `json:"filename"`
	Title     string `json:"title"`
	BodyText  string `json:"body_text"`
	BodyBytes int    `json:"body_bytes"`
	// Note 只在正文为空/极少时出现：课件用 JS 渲染内容时，纯文本提取拿不到多少东西，
	// 说清楚比返回空字符串更有用。
	Note string `json:"note,omitempty"`
}

type listQuizMistakesInput struct {
	FolderPath string `json:"folder_path,omitempty" jsonschema:"folder path relative to the token root; empty means the whole token root"`
	Limit      int    `json:"limit,omitempty" jsonschema:"maximum mistakes, 1-100; defaults to 20"`
}

type quizMistake struct {
	PageID      string   `json:"page_id"`
	FolderID    int64    `json:"folder_id"`
	Filename    string   `json:"filename"`
	Title       string   `json:"title"`
	QID         string   `json:"qid"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	AnswerIndex int      `json:"answer_index"`
	LastAnswer  string   `json:"last_answer"`
	Attempts    int      `json:"attempts"`
	Wrongs      int      `json:"wrongs"`
	LastAt      int64    `json:"last_at"`
}

type listQuizMistakesOutput struct {
	Count    int           `json:"count"`
	Mistakes []quizMistake `json:"mistakes"`
}

type getCourseMetaInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root. A course root or any folder inside it works"`
}

type courseRecord struct {
	ID        int64  `json:"id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

type getCourseMetaOutput struct {
	FolderID       int64          `json:"folder_id"`
	FolderPath     string         `json:"folder_path"`
	CourseFolderID int64          `json:"course_folder_id"`
	CoursePath     string         `json:"course_path"`
	Mission        string         `json:"mission"`
	Notes          string         `json:"notes"`
	NotesBy        string         `json:"notes_by"`
	UpdatedAt      int64          `json:"updated_at"`
	Records        []courseRecord `json:"records"`
}

type setCourseMetaInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; the folder must be a course root or live inside one"`
	Notes      string `json:"notes" jsonschema:"new course notes, up to 8000 characters; replaces the previous notes"`
	// 传了 mission 就直接拒绝：MISSION 只能由人在后台写。
	Mission *string `json:"mission,omitempty" jsonschema:"do not send this: MISSION is human-only and sending it fails the call"`
}

type setCourseMetaOutput struct {
	Status         string `json:"status"`
	CourseFolderID int64  `json:"course_folder_id"`
	CoursePath     string `json:"course_path"`
	Notes          string `json:"notes"`
	NotesBy        string `json:"notes_by"`
	UpdatedAt      int64  `json:"updated_at"`
}

type appendLearningRecordInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; records are attached to the course root of this folder"`
	Body       string `json:"body" jsonschema:"what was studied and where it got stuck, up to 8000 characters; records are append-only"`
}

type appendLearningRecordOutput struct {
	ID             int64  `json:"id"`
	Author         string `json:"author"`
	CourseFolderID int64  `json:"course_folder_id"`
	CoursePath     string `json:"course_path"`
	CreatedAt      int64  `json:"created_at"`
}

type listLearningRecordsInput struct {
	FolderPath string `json:"folder_path,omitempty" jsonschema:"folder path relative to the token root; empty means the token root"`
	Limit      int    `json:"limit,omitempty" jsonschema:"maximum records, 1-100; defaults to 20"`
}

type getLessonGuideInput struct{}

type getLessonGuideOutput struct {
	Guide string `json:"guide"`
	URI   string `json:"uri"`
	Bytes int    `json:"bytes"`
}

type listLessonRevisionsInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Filename   string `json:"filename" jsonschema:"HTML filename; site-root tokens can read revisions of any lesson, folder-scoped tokens only source=mcp"`
}

type lessonRevision struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

type listLessonRevisionsOutput struct {
	PageID   string           `json:"page_id"`
	Filename string           `json:"filename"`
	Title    string           `json:"title"`
	Items    []lessonRevision `json:"items"`
}

type restoreLessonRevisionInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Filename   string `json:"filename" jsonschema:"HTML filename; site-root tokens can restore any lesson, folder-scoped tokens only source=mcp"`
	RevisionID int64  `json:"revision_id" jsonschema:"revision id from list_lesson_revisions"`
}

type restoreLessonRevisionOutput struct {
	Status     string `json:"status"`
	PageID     string `json:"page_id"`
	Filename   string `json:"filename"`
	Title      string `json:"title"`
	RevisionID int64  `json:"revision_id"`
	RestoredAt int64  `json:"restored_at"`
}

type listLearningRecordsOutput struct {
	CourseFolderID int64          `json:"course_folder_id"`
	CoursePath     string         `json:"course_path"`
	Count          int            `json:"count"`
	Records        []courseRecord `json:"records"`
}

type setFolderVisibilityInput struct {
	FolderPath string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Visibility string `json:"visibility" jsonschema:"one of public, private or inherit; only folders created by MCP and containing no admin lessons can be changed"`
}

type setFolderVisibilityOutput struct {
	Status          string `json:"status"`
	FolderID        int64  `json:"folder_id"`
	FolderPath      string `json:"folder_path"`
	IsPublic        *int   `json:"is_public"`
	EffectivePublic bool   `json:"effective_public"`
}

func registerMCPTools(server *mcp.Server, s *Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_folders",
		Title:       "List folders",
		Description: "List every course folder under the token root as exact relative paths (with depth, child_count, lesson_count and effective visibility). Call this before uploading so existing folders are reused instead of creating near-duplicate names.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpListFolders)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "ensure_folder",
		Title:       "Ensure folder",
		Description: "Create a folder path if it does not exist. New folders are created explicitly private (is_public=0), regardless of parent visibility. upload_lesson can also create missing folders, so call this only when you need the folder before writing files.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpEnsureFolder)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "upload_lesson",
		Title:       "Upload lesson",
		Description: "Upload or replace exactly one HTML document in a folder. Reuse an existing folder_path from list_folders; missing folders are created automatically when the token has folders:create, and the created paths are returned in created_folders. Same filename with different content is replaced; same content is skipped. For a multi-file lesson call this tool once per file with the same folder_path.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpUploadLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "upload_lessons",
		Title:       "Upload multiple lessons atomically",
		Description: "Upload one or more HTML documents into one folder, all in a single transaction: either every file is written or none is. Reuse an existing folder_path from list_folders; a missing folder is created inside the same transaction and returned in created_folders. Duplicate filenames in one batch are rejected. Use this instead of upload_lesson whenever a lesson has more than one file.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpUploadLessons)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_lessons",
		Title:       "List lessons",
		Description: "List lesson metadata in one folder.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpListLessons)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_lessons",
		Title:       "Search lessons",
		Description: "Search every lesson under the token root by filename, title or body text. Returns metadata only (including source), never HTML. Admin lessons are discoverable but not modifiable.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpSearchLessons)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "delete_lesson",
		Title:       "Delete lesson",
		Description: "Delete one lesson. A site-root token can delete any lesson (the content is archived to data/trash first); a folder-scoped token can only delete lessons with source=mcp. Call search_lessons or list_lessons first to confirm the file.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpDeleteLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "rename_lesson",
		Title:       "Rename lesson",
		Description: "Rename a lesson file inside the same folder. Site-root tokens can rename any lesson; folder-scoped tokens only lessons with source=mcp. The new filename must not collide with an existing file in that folder.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpRenameLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "move_lesson",
		Title:       "Move lesson",
		Description: "Move a lesson to another folder under the token root, creating missing folders when allowed. Site-root tokens can move any lesson; folder-scoped tokens only lessons with source=mcp. Destination must not already contain the same filename.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpMoveLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "set_folder_visibility",
		Title:       "Set folder visibility",
		Description: "Set a folder to public, private or inherit. Only folders created by MCP whose subtree contains no admin lessons can be changed; this prevents publishing reviewed human content by accident.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpSetFolderVisibility)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_lesson",
		Title:       "Get lesson body text",
		Description: "Read the readable body of one lesson as plain text: scripts, styles and HTML tags are stripped and the text is capped at 200KB. Never returns HTML. Requires a token with the lessons:content scope; every call is written to the audit log. Use search_lessons or list_lessons first to get the exact folder_path and filename.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpGetLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_quiz_mistakes",
		Title:       "List quiz mistakes",
		Description: "List questions whose most recent attempt was wrong, aggregated per lesson and question: wrong count, question text snapshot, options and the index of the correct option. Ordering is most-wrong first, then longest since the last attempt. Use it to decide what to review; use get_lesson to read the explanation around a question. Questions answered correctly on the latest attempt are excluded.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpListQuizMistakes)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_course_meta",
		Title:       "Get course status",
		Description: "Read the course status of the folder's course root: MISSION (set by the human), notes (last writer in notes_by), and the 5 most recent learning records. A folder only belongs to a course after the human writes a MISSION on it or on one of its ancestors. Reading progress is not exposed here.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpGetCourseMeta)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "set_course_meta",
		Title:       "Set course notes",
		Description: "Replace the course notes of the course root that the folder belongs to. MISSION cannot be written: sending a mission field fails with 'mission is human-only'. Notes are capped at 8000 characters and the last writer is recorded as ai.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpSetCourseMeta)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "append_learning_record",
		Title:       "Append learning record",
		Description: "Append one learning record (author=ai) to the course root of the folder. Records are append-only by design: there is no tool to edit or delete one. Use it after a study session to capture what was studied and where it got stuck, in the user's own words.",
		Annotations: &mcp.ToolAnnotations{
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpAppendLearningRecord)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_learning_records",
		Title:       "List learning records",
		Description: "List the learning records of the folder's course root, newest first. Defaults to 20 and caps at 100. Each record reports its author (human or ai) and creation time.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpListLearningRecords)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_lesson_guide",
		Title:       "Get lesson writing guide",
		Description: "Return the full lesson writing guide (single-file HTML, inline CSS/JS, meta lesson number, QS question array, window.__teach.report hook, step-through animation, self-check list). Read it before writing or rewriting a lesson; do not rely on memory. The same text is also available as resource teach://guide/lesson-format.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpGetLessonGuide)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_lesson_revisions",
		Title:       "List lesson revisions",
		Description: "List the recent saved versions (up to 3) of a lesson: id, title, size and time. Site-root tokens can read revisions of any lesson; folder-scoped tokens only lessons with source=mcp. Use it before restoring, then call restore_lesson_revision.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpListLessonRevisions)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "restore_lesson_revision",
		Title:       "Restore lesson revision",
		Description: "Restore a lesson to one of its saved versions. The current content is snapshotted first, so restoring is reversible. Site-root tokens can restore any lesson; folder-scoped tokens only lessons with source=mcp.",
		Annotations: &mcp.ToolAnnotations{
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(false),
		},
	}, s.mcpRestoreLessonRevision)
}

func (s *Server) mcpListFolders(ctx context.Context, req *mcp.CallToolRequest, in listFoldersInput) (*mcp.CallToolResult, listFoldersOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, listFoldersOutput{}, err
	}
	if err := requireScope(ti, "folders:read"); err != nil {
		return nil, listFoldersOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, listFoldersOutput{}, err
	}

	target, err := s.resolveFolder(ctx, s.store.DB, rootID, in.Path, false, nil)
	if err != nil {
		return nil, listFoldersOutput{}, err
	}

	folders, err := s.store.Folders(ctx, s.store.DB)
	if err != nil {
		return nil, listFoldersOutput{}, err
	}
	counts, err := s.store.PageCounts(ctx, s.store.DB)
	if err != nil {
		return nil, listFoldersOutput{}, err
	}

	byID := make(map[int64]db.Folder, len(folders))
	children := make(map[int64][]db.Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
		children[f.ParentID] = append(children[f.ParentID], f)
	}

	paths := make(map[int64]string, len(folders))
	if err := buildFolderPaths(rootID, "", children, paths, map[int64]bool{rootID: true}, 0); err != nil {
		return nil, listFoldersOutput{}, err
	}

	out := listFoldersOutput{RootFolderID: rootID, Folders: []folderInfo{}}
	var walk func(id int64, depth int)
	walk = func(id int64, depth int) {
		for _, f := range children[id] {
			// paths 由 buildFolderPaths 生成，已经排除了站点根的自引用
			// 和不可达节点；这里只走它登记过的目录。
			if _, ok := paths[f.ID]; !ok {
				continue
			}
			out.Folders = append(out.Folders, folderInfo{
				ID:              f.ID,
				ParentID:        f.ParentID,
				Name:            f.Name,
				Path:            paths[f.ID],
				Depth:           depth,
				ChildCount:      len(children[f.ID]),
				IsPublic:        f.IsPublic,
				EffectivePublic: db.EffectivePublic(byID, f.ID),
				LessonCount:     counts[f.ID],
			})
			walk(f.ID, depth+1)
		}
	}
	walk(target.ID, 1)

	s.log.Info("mcp_tool", "tool", "list_folders", "token_id", ti.UserID, "path", in.Path, "count", len(out.Folders), "ip", mcpClientIP(req))
	return nil, out, nil
}

// buildFolderPaths 从 rootID 向下展开路径。站点根 id=1 的 parent_id 也是 1，
// 必须跳过自引用，否则以 / 为根的 token 会无限递归。
func buildFolderPaths(id int64, prefix string, children map[int64][]db.Folder, paths map[int64]string, seen map[int64]bool, depth int) error {
	if depth > mcpMaxDepth {
		return errors.New("folder tree is too deep")
	}
	for _, f := range children[id] {
		if f.ID == id || seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		path := f.Name
		if prefix != "" {
			path = prefix + "/" + f.Name
		}
		paths[f.ID] = path
		if err := buildFolderPaths(f.ID, path, children, paths, seen, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) mcpEnsureFolder(ctx context.Context, req *mcp.CallToolRequest, in ensureFolderInput) (*mcp.CallToolResult, ensureFolderOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, ensureFolderOutput{}, err
	}
	if err := requireScope(ti, "folders:create"); err != nil {
		return nil, ensureFolderOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, ensureFolderOutput{}, err
	}

	var created []string
	tx, err := s.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, ensureFolderOutput{}, err
	}
	defer func() { _ = tx.Rollback() }()

	folder, err := s.resolveFolder(ctx, tx, rootID, in.Path, true, &created)
	if err != nil {
		return nil, ensureFolderOutput{}, err
	}
	if err := tx.Commit(); err != nil {
		return nil, ensureFolderOutput{}, err
	}

	path := strings.Trim(strings.TrimSpace(in.Path), "/")
	s.log.Info("mcp_tool", "tool", "ensure_folder", "token_id", ti.UserID, "path", path, "folder_id", folder.ID, "created", len(created), "ip", mcpClientIP(req))
	return nil, ensureFolderOutput{ID: folder.ID, Path: path, Created: created}, nil
}

// resolveFolderForWrite 只在目录缺失时才要求 folders:create。
// 目录已存在时，写入只需要 lessons:write（调用方负责先检查）。
func (s *Server) resolveFolderForWrite(ctx context.Context, q db.Querier, ti *sdkAuth.TokenInfo, rootID int64, rawPath string, created *[]string) (*db.Folder, error) {
	folder, err := s.resolveFolder(ctx, q, rootID, rawPath, false, nil)
	if errors.Is(err, errMCPFolderNotFound) {
		if serr := requireScope(ti, "folders:create"); serr != nil {
			return nil, fmt.Errorf("folder %q does not exist: %w", strings.Trim(strings.TrimSpace(rawPath), "/"), serr)
		}
		return s.resolveFolder(ctx, q, rootID, rawPath, true, created)
	}
	return folder, err
}

func (s *Server) mcpUploadLesson(ctx context.Context, req *mcp.CallToolRequest, in uploadLessonInput) (*mcp.CallToolResult, uploadLessonOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, uploadLessonOutput{}, err
	}
	if err := requireScope(ti, "lessons:write"); err != nil {
		return nil, uploadLessonOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, uploadLessonOutput{}, err
	}
	if in.Lesson < 0 {
		return nil, uploadLessonOutput{}, errors.New("lesson must be non-negative")
	}
	if !validFilename(in.Filename) {
		return nil, uploadLessonOutput{}, errors.New("filename must be .html/.htm, at most 128 characters, and must not contain / \\ ..")
	}

	raw := []byte(in.HTML)
	prep, code := preparePage(in.Filename, raw)
	if code != "" {
		return nil, uploadLessonOutput{}, mcpPrepareError(code)
	}

	sort := int64(0)
	if in.Lesson > 0 {
		sort = int64(in.Lesson) * 1000
	} else if lesson, ok := content.MetaLesson(raw); ok {
		sort = int64(lesson) * 1000
	}

	var created []string
	tx, err := s.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, uploadLessonOutput{}, err
	}
	defer func() { _ = tx.Rollback() }()

	folder, err := s.resolveFolderForWrite(ctx, tx, ti, rootID, in.FolderPath, &created)
	if err != nil {
		return nil, uploadLessonOutput{}, err
	}

	status, meta, err := s.ingestPage(ctx, tx, folder.ID, in.Filename, raw, prep, sort, db.SourceMCP, siteAdminToken(ti))
	if err != nil {
		return nil, uploadLessonOutput{}, err
	}
	if err := tx.Commit(); err != nil {
		return nil, uploadLessonOutput{}, err
	}

	effective := false
	if folders, err := s.store.Folders(ctx, s.store.DB); err == nil {
		byID := make(map[int64]db.Folder, len(folders))
		for _, f := range folders {
			byID[f.ID] = f
		}
		effective = db.EffectivePublic(byID, folder.ID)
	}

	out := uploadLessonOutput{
		Status:          status,
		PageID:          meta.ID,
		FolderID:        folder.ID,
		FolderPath:      strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		Filename:        meta.Filename,
		Title:           meta.Title,
		Size:            meta.Size,
		SHA256:          meta.SHA256,
		Sort:            meta.Sort,
		EffectivePublic: effective,
		URL:             s.mcpBaseURL(req) + pageURL(meta.FolderID, meta.Filename),
		CreatedFolders:  created,
	}
	if status == "skipped" && meta.Filename != in.Filename {
		out.ExistingFilename = meta.Filename
	}

	s.log.Info("mcp_tool",
		"tool", "upload_lesson",
		"token_id", ti.UserID,
		"folder_id", folder.ID,
		"page_id", meta.ID,
		"status", status,
		"filename", meta.Filename,
		"bytes", len(raw),
		"effective_public", effective,
		"ip", mcpClientIP(req),
	)
	return nil, out, nil
}

func (s *Server) mcpUploadLessons(ctx context.Context, req *mcp.CallToolRequest, in uploadLessonsInput) (*mcp.CallToolResult, uploadLessonsOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, uploadLessonsOutput{}, err
	}
	if err := requireScope(ti, "lessons:write"); err != nil {
		return nil, uploadLessonsOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, uploadLessonsOutput{}, err
	}
	if len(in.Files) == 0 {
		return nil, uploadLessonsOutput{}, errors.New("files must contain at least one file")
	}
	if len(in.Files) > mcpMaxBatchFiles {
		return nil, uploadLessonsOutput{}, fmt.Errorf("a batch may contain at most %d files", mcpMaxBatchFiles)
	}

	// 全部校验放在开事务之前：任何一篇不合规，整批不落库。
	preps := make([]*preparedPage, len(in.Files))
	sorts := make([]int64, len(in.Files))
	seen := make(map[string]bool, len(in.Files))
	var total int64
	for i, f := range in.Files {
		if f.Lesson < 0 {
			return nil, uploadLessonsOutput{}, fmt.Errorf("file %q: lesson must be non-negative", f.Filename)
		}
		if !validFilename(f.Filename) {
			return nil, uploadLessonsOutput{}, fmt.Errorf("file %q: filename must be .html/.htm, at most 128 characters, and must not contain / \\ ..", f.Filename)
		}
		if seen[f.Filename] {
			return nil, uploadLessonsOutput{}, fmt.Errorf("duplicate filename in batch: %s", f.Filename)
		}
		seen[f.Filename] = true

		raw := []byte(f.HTML)
		total += int64(len(raw))
		if total > mcpMaxBodyBytes {
			return nil, uploadLessonsOutput{}, fmt.Errorf("total HTML in one batch must not exceed %d MB", mcpMaxBodyBytes>>20)
		}
		prep, code := preparePage(f.Filename, raw)
		if code != "" {
			return nil, uploadLessonsOutput{}, fmt.Errorf("file %q: %w", f.Filename, mcpPrepareError(code))
		}
		preps[i] = prep
		if f.Lesson > 0 {
			sorts[i] = int64(f.Lesson) * 1000
		} else if lesson, ok := content.MetaLesson(raw); ok {
			sorts[i] = int64(lesson) * 1000
		}
	}

	var created []string
	tx, err := s.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, uploadLessonsOutput{}, err
	}
	defer func() { _ = tx.Rollback() }()

	folder, err := s.resolveFolderForWrite(ctx, tx, ti, rootID, in.FolderPath, &created)
	if err != nil {
		return nil, uploadLessonsOutput{}, err
	}

	out := uploadLessonsOutput{
		Status:         "committed",
		FolderID:       folder.ID,
		FolderPath:     strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		CreatedFolders: created,
		Files:          make([]uploadedFileInfo, 0, len(in.Files)),
	}
	for i, f := range in.Files {
		status, meta, err := s.ingestPage(ctx, tx, folder.ID, f.Filename, []byte(f.HTML), preps[i], sorts[i], db.SourceMCP, siteAdminToken(ti))
		if err != nil {
			return nil, uploadLessonsOutput{}, fmt.Errorf("file %q: %w", f.Filename, err)
		}
		out.Files = append(out.Files, uploadedFileInfo{
			Filename: meta.Filename,
			PageID:   meta.ID,
			Status:   status,
			Title:    meta.Title,
			Size:     meta.Size,
			SHA256:   meta.SHA256,
			Sort:     meta.Sort,
		})
	}
	if err := tx.Commit(); err != nil {
		return nil, uploadLessonsOutput{}, err
	}

	if folders, err := s.store.Folders(ctx, s.store.DB); err == nil {
		byID := make(map[int64]db.Folder, len(folders))
		for _, f := range folders {
			byID[f.ID] = f
		}
		out.EffectivePublic = db.EffectivePublic(byID, folder.ID)
	}

	s.log.Info("mcp_tool",
		"tool", "upload_lessons",
		"token_id", ti.UserID,
		"folder_id", folder.ID,
		"files", len(out.Files),
		"created_folders", len(created),
		"effective_public", out.EffectivePublic,
		"ip", mcpClientIP(req),
	)
	return nil, out, nil
}

func (s *Server) mcpListLessons(ctx context.Context, req *mcp.CallToolRequest, in listLessonsInput) (*mcp.CallToolResult, listLessonsOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, listLessonsOutput{}, err
	}
	if err := requireScope(ti, "lessons:read"); err != nil {
		return nil, listLessonsOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, listLessonsOutput{}, err
	}

	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, in.FolderPath, false, nil)
	if err != nil {
		return nil, listLessonsOutput{}, err
	}
	pages, err := s.store.PagesByFolder(ctx, s.store.DB, folder.ID)
	if err != nil {
		return nil, listLessonsOutput{}, err
	}
	folders, err := s.store.Folders(ctx, s.store.DB)
	if err != nil {
		return nil, listLessonsOutput{}, err
	}
	byID := make(map[int64]db.Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}

	out := listLessonsOutput{
		FolderID:        folder.ID,
		FolderPath:      strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		EffectivePublic: db.EffectivePublic(byID, folder.ID),
		Lessons:         make([]lessonInfo, 0, len(pages)),
	}
	for _, p := range pages {
		out.Lessons = append(out.Lessons, lessonInfo{
			ID:        p.ID,
			Filename:  p.Filename,
			Title:     p.Title,
			Source:    p.Source,
			Size:      p.Size,
			SHA256:    p.SHA256,
			Sort:      p.Sort,
			UpdatedAt: p.UpdatedAt,
			URL:       s.mcpBaseURL(req) + pageURL(p.FolderID, p.Filename),
		})
	}

	s.log.Info("mcp_tool", "tool", "list_lessons", "token_id", ti.UserID, "folder_id", folder.ID, "count", len(out.Lessons), "ip", mcpClientIP(req))
	return nil, out, nil
}

func (s *Server) mcpSearchLessons(ctx context.Context, req *mcp.CallToolRequest, in searchLessonsInput) (*mcp.CallToolResult, searchLessonsOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, searchLessonsOutput{}, err
	}
	if err := requireScope(ti, "lessons:read"); err != nil {
		return nil, searchLessonsOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, searchLessonsOutput{}, err
	}

	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, searchLessonsOutput{}, errors.New("query must not be empty")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	pages, err := s.store.SearchPagesInTree(ctx, s.store.DB, rootID, "%"+escapeLike(query)+"%", limit)
	if err != nil {
		return nil, searchLessonsOutput{}, err
	}

	folders, err := s.store.Folders(ctx, s.store.DB)
	if err != nil {
		return nil, searchLessonsOutput{}, err
	}
	children := make(map[int64][]db.Folder, len(folders))
	for _, f := range folders {
		children[f.ParentID] = append(children[f.ParentID], f)
	}
	paths := make(map[int64]string, len(folders))
	if err := buildFolderPaths(rootID, "", children, paths, map[int64]bool{rootID: true}, 0); err != nil {
		return nil, searchLessonsOutput{}, err
	}

	out := searchLessonsOutput{Query: query, Count: len(pages), Lessons: make([]searchedLesson, 0, len(pages))}
	for _, p := range pages {
		out.Lessons = append(out.Lessons, searchedLesson{
			PageID:     p.ID,
			FolderID:   p.FolderID,
			FolderPath: paths[p.FolderID],
			Filename:   p.Filename,
			Title:      p.Title,
			Source:     p.Source,
			Size:       p.Size,
			SHA256:     p.SHA256,
			UpdatedAt:  p.UpdatedAt,
			URL:        s.mcpBaseURL(req) + pageURL(p.FolderID, p.Filename),
		})
	}

	s.log.Info("mcp_tool", "tool", "search_lessons", "token_id", ti.UserID, "count", out.Count, "ip", mcpClientIP(req))
	return nil, out, nil
}

// resolveLesson 解析 folder_path + filename，并确认课件存在。
func (s *Server) resolveLesson(ctx context.Context, rootID int64, folderPath, filename string) (*db.PageMeta, *db.Folder, error) {
	if !validFilename(filename) {
		return nil, nil, errors.New("filename must be .html/.htm, at most 128 characters, and must not contain / \\ ..")
	}
	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, folderPath, false, nil)
	if err != nil {
		return nil, nil, err
	}
	p, err := s.store.PageByFolderFilename(ctx, s.store.DB, folder.ID, filename)
	if errors.Is(err, db.ErrNotFound) {
		return nil, nil, fmt.Errorf("lesson %q not found in folder %q", filename, strings.Trim(strings.TrimSpace(folderPath), "/"))
	}
	if err != nil {
		return nil, nil, err
	}
	return p, folder, nil
}

// siteAdminToken 判断这个 token 是不是「站点根 token」（第二管理员）。
// 只有它才能管理 source=admin 的课件；子目录 token 仍然只能动自己写的。
func siteAdminToken(ti *sdkAuth.TokenInfo) bool {
	root, err := tokenRootID(ti)
	return err == nil && root == 1
}

func requireManageableLesson(ti *sdkAuth.TokenInfo, p *db.PageMeta) error {
	if p.Source == db.SourceMCP || siteAdminToken(ti) {
		return nil
	}
	return fmt.Errorf("lesson %q was uploaded by %s; this token is folder-scoped, so it can only manage lessons with source=mcp (use a site-root token for full CRUD)", p.Filename, p.Source)
}

func (s *Server) mcpDeleteLesson(ctx context.Context, req *mcp.CallToolRequest, in deleteLessonInput) (*mcp.CallToolResult, deleteLessonOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, deleteLessonOutput{}, err
	}
	if err := requireScope(ti, "lessons:manage"); err != nil {
		return nil, deleteLessonOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, deleteLessonOutput{}, err
	}

	p, _, err := s.resolveLesson(ctx, rootID, in.FolderPath, in.Filename)
	if err != nil {
		return nil, deleteLessonOutput{}, err
	}
	if err := requireManageableLesson(ti, p); err != nil {
		return nil, deleteLessonOutput{}, err
	}
	// 删除是不可逆的（没有回收站 UI），所以先归档再删；归档失败就不删。
	archived, err := s.store.ArchivePage(ctx, s.store.DB, s.dataDir(), p.ID, "mcp:"+ti.UserID, time.Now())
	if err != nil {
		return nil, deleteLessonOutput{}, fmt.Errorf("refusing to delete: backup failed: %w", err)
	}
	if err := s.store.DeletePage(ctx, s.store.DB, p.ID); err != nil {
		return nil, deleteLessonOutput{}, err
	}

	out := deleteLessonOutput{
		Status:     "deleted",
		ArchivedTo: archived,
		PageID:     p.ID,
		FolderPath: strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		Filename:   p.Filename,
	}
	s.log.Info("mcp_tool", "tool", "delete_lesson", "token_id", ti.UserID, "page_id", p.ID,
		"filename", p.Filename, "archived_to", archived, "ip", mcpClientIP(req))
	return nil, out, nil
}

func (s *Server) mcpRenameLesson(ctx context.Context, req *mcp.CallToolRequest, in renameLessonInput) (*mcp.CallToolResult, renameLessonOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, renameLessonOutput{}, err
	}
	if err := requireScope(ti, "lessons:manage"); err != nil {
		return nil, renameLessonOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, renameLessonOutput{}, err
	}
	if !validFilename(in.NewFilename) {
		return nil, renameLessonOutput{}, errors.New("new_filename must be .html/.htm, at most 128 characters, and must not contain / \\ ..")
	}

	p, folder, err := s.resolveLesson(ctx, rootID, in.FolderPath, in.Filename)
	if err != nil {
		return nil, renameLessonOutput{}, err
	}
	if err := requireManageableLesson(ti, p); err != nil {
		return nil, renameLessonOutput{}, err
	}

	status := "unchanged"
	filename := p.Filename
	if in.NewFilename != p.Filename {
		other, err := s.store.PageByFolderFilename(ctx, s.store.DB, folder.ID, in.NewFilename)
		if err == nil && other.ID != p.ID {
			return nil, renameLessonOutput{}, fmt.Errorf("folder already contains %q", in.NewFilename)
		}
		if err != nil && !errors.Is(err, db.ErrNotFound) {
			return nil, renameLessonOutput{}, err
		}
		if err := s.store.UpdatePageFilename(ctx, s.store.DB, p.ID, in.NewFilename, db.NowUnix()); err != nil {
			if errors.Is(err, db.ErrConflict) {
				return nil, renameLessonOutput{}, fmt.Errorf("folder already contains %q", in.NewFilename)
			}
			return nil, renameLessonOutput{}, err
		}
		status = "renamed"
		filename = in.NewFilename
	}

	out := renameLessonOutput{
		Status:      status,
		PageID:      p.ID,
		FolderPath:  strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		OldFilename: p.Filename,
		Filename:    filename,
		URL:         s.mcpBaseURL(req) + pageURL(folder.ID, filename),
	}
	s.log.Info("mcp_tool", "tool", "rename_lesson", "token_id", ti.UserID, "page_id", p.ID, "old", p.Filename, "new", filename, "ip", mcpClientIP(req))
	return nil, out, nil
}

func (s *Server) mcpMoveLesson(ctx context.Context, req *mcp.CallToolRequest, in moveLessonInput) (*mcp.CallToolResult, moveLessonOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, moveLessonOutput{}, err
	}
	if err := requireScope(ti, "lessons:manage"); err != nil {
		return nil, moveLessonOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, moveLessonOutput{}, err
	}

	p, _, err := s.resolveLesson(ctx, rootID, in.FolderPath, in.Filename)
	if err != nil {
		return nil, moveLessonOutput{}, err
	}
	if err := requireManageableLesson(ti, p); err != nil {
		return nil, moveLessonOutput{}, err
	}

	var created []string
	tx, err := s.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, moveLessonOutput{}, err
	}
	defer func() { _ = tx.Rollback() }()

	dest, err := s.resolveFolderForWrite(ctx, tx, ti, rootID, in.ToFolderPath, &created)
	if err != nil {
		return nil, moveLessonOutput{}, err
	}

	status := "unchanged"
	if dest.ID != p.FolderID {
		other, err := s.store.PageByFolderFilename(ctx, tx, dest.ID, p.Filename)
		if err == nil && other.ID != p.ID {
			return nil, moveLessonOutput{}, fmt.Errorf("destination folder already contains %q", p.Filename)
		}
		if err != nil && !errors.Is(err, db.ErrNotFound) {
			return nil, moveLessonOutput{}, err
		}
		if err := s.store.UpdatePageMeta(ctx, tx, p.ID, dest.ID, p.Title, p.Sort, db.NowUnix()); err != nil {
			if errors.Is(err, db.ErrConflict) {
				return nil, moveLessonOutput{}, fmt.Errorf("destination folder already contains %q", p.Filename)
			}
			return nil, moveLessonOutput{}, err
		}
		status = "moved"
	}
	if err := tx.Commit(); err != nil {
		return nil, moveLessonOutput{}, err
	}

	out := moveLessonOutput{
		Status:          status,
		PageID:          p.ID,
		Filename:        p.Filename,
		FromFolderPath:  strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		ToFolderPath:    strings.Trim(strings.TrimSpace(in.ToFolderPath), "/"),
		CreatedFolders:  created,
		URL:             s.mcpBaseURL(req) + pageURL(dest.ID, p.Filename),
		EffectivePublic: false,
	}
	if folders, err := s.store.Folders(ctx, s.store.DB); err == nil {
		byID := make(map[int64]db.Folder, len(folders))
		for _, f := range folders {
			byID[f.ID] = f
		}
		out.EffectivePublic = db.EffectivePublic(byID, dest.ID)
	}

	s.log.Info("mcp_tool", "tool", "move_lesson", "token_id", ti.UserID, "page_id", p.ID, "from_folder", p.FolderID, "to_folder", dest.ID, "status", status, "ip", mcpClientIP(req))
	return nil, out, nil
}

func (s *Server) mcpSetFolderVisibility(ctx context.Context, req *mcp.CallToolRequest, in setFolderVisibilityInput) (*mcp.CallToolResult, setFolderVisibilityOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, setFolderVisibilityOutput{}, err
	}
	if err := requireScope(ti, "folders:write"); err != nil {
		return nil, setFolderVisibilityOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, setFolderVisibilityOutput{}, err
	}

	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, in.FolderPath, false, nil)
	if err != nil {
		return nil, setFolderVisibilityOutput{}, err
	}
	if folder.Source != db.SourceMCP {
		return nil, setFolderVisibilityOutput{}, fmt.Errorf("folder %q was created by %s; only folders created by MCP can change visibility", strings.Trim(strings.TrimSpace(in.FolderPath), "/"), folder.Source)
	}
	adminPages, err := s.store.SubtreeAdminPageCount(ctx, s.store.DB, folder.ID)
	if err != nil {
		return nil, setFolderVisibilityOutput{}, err
	}
	if adminPages > 0 {
		return nil, setFolderVisibilityOutput{}, fmt.Errorf("folder %q contains %d admin lesson(s) in its subtree; refusing to change visibility", strings.Trim(strings.TrimSpace(in.FolderPath), "/"), adminPages)
	}

	var target *int
	switch strings.ToLower(strings.TrimSpace(in.Visibility)) {
	case "public":
		target = intPtr(1)
	case "private":
		target = intPtr(0)
	case "inherit":
		target = nil
	default:
		return nil, setFolderVisibilityOutput{}, errors.New("visibility must be one of: public, private, inherit")
	}

	status := "unchanged"
	if !samePublic(folder.IsPublic, target) {
		folder.IsPublic = target
		if err := s.store.UpdateFolder(ctx, s.store.DB, folder); err != nil {
			return nil, setFolderVisibilityOutput{}, err
		}
		status = "updated"
	}

	out := setFolderVisibilityOutput{
		Status:          status,
		FolderID:        folder.ID,
		FolderPath:      strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		IsPublic:        folder.IsPublic,
		EffectivePublic: false,
	}
	if folders, err := s.store.Folders(ctx, s.store.DB); err == nil {
		byID := make(map[int64]db.Folder, len(folders))
		for _, f := range folders {
			byID[f.ID] = f
		}
		out.EffectivePublic = db.EffectivePublic(byID, folder.ID)
	}

	s.log.Info("mcp_tool", "tool", "set_folder_visibility", "token_id", ti.UserID, "folder_id", folder.ID, "visibility", in.Visibility, "status", status, "ip", mcpClientIP(req))
	return nil, out, nil
}

func samePublic(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func mcpPrepareError(code string) error {
	switch code {
	case "too_large":
		return errors.New("lesson is larger than 8MB")
	case "invalid_encoding":
		return errors.New("lesson is not valid UTF-8")
	case "invalid_html":
		return errors.New("lesson must contain <html or <!doctype")
	case "invalid_filename":
		return errors.New("invalid filename")
	default:
		return errors.New("lesson validation failed")
	}
}

func boolPtr(v bool) *bool { return &v }

func intPtr(v int) *int { return &v }

// mcpGetLesson 读一份课件的可读正文。正文在入库时已经剥掉 script/style
// 并截断到 200KB，这里不再二次处理，也不返回 HTML。
func (s *Server) mcpGetLesson(ctx context.Context, req *mcp.CallToolRequest, in getLessonInput) (*mcp.CallToolResult, getLessonOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, getLessonOutput{}, err
	}
	if err := requireScope(ti, "lessons:content"); err != nil {
		// 直接把「怎么开这个权限」告诉 AI，它才能转述给人，而不是只说 401。
		return nil, getLessonOutput{}, errors.New("this tool needs the lessons:content scope; create a token with -mcp-token-scopes '...lessons:content' and -mcp-token-days 30 (max), then use that token")
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, getLessonOutput{}, err
	}

	filename := strings.TrimSpace(in.Filename)
	if !validFilename(filename) {
		return nil, getLessonOutput{}, errors.New("invalid filename")
	}
	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, in.FolderPath, false, nil)
	if err != nil {
		return nil, getLessonOutput{}, err
	}
	page, err := s.store.PageContent(ctx, s.store.DB, folder.ID, filename)
	if errors.Is(err, db.ErrNotFound) {
		return nil, getLessonOutput{}, errors.New("lesson not found")
	}
	if err != nil {
		return nil, getLessonOutput{}, err
	}

	// 审计失败不阻断读取（正文已经拿到，挡回去只会让 AI 重试），但必须留日志。
	if err := s.store.InsertAudit(ctx, s.store.DB, ti.UserID, "get_lesson", page.ID, time.Now().Unix()); err != nil {
		s.log.Error("写入读正文审计失败", "err", err, "page_id", page.ID, "token_id", ti.UserID)
	}

	note := ""
	if utf8.RuneCountInString(page.BodyText) < 40 {
		note = "几乎没取到静态文本：正文可能是用 JavaScript 渲染的（script/style 会被剥掉）。题目内容在脚本里，用 list_quiz_mistakes 读；完整 HTML 不通过 MCP 返回。"
	}

	s.log.Info("mcp_tool", "tool", "get_lesson", "token_id", ti.UserID, "page_id", page.ID,
		"body_bytes", len(page.BodyText), "note", note != "", "ip", mcpClientIP(req))
	return nil, getLessonOutput{
		PageID:    page.ID,
		FolderID:  page.FolderID,
		Filename:  page.Filename,
		Title:     page.Title,
		BodyText:  page.BodyText,
		BodyBytes: len(page.BodyText),
		Note:      note,
	}, nil
}

// mcpListQuizMistakes 只读错题：最近一次答错的才出现，按错误次数和间隔排序。
func (s *Server) mcpListQuizMistakes(ctx context.Context, req *mcp.CallToolRequest, in listQuizMistakesInput) (*mcp.CallToolResult, listQuizMistakesOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, listQuizMistakesOutput{}, err
	}
	if err := requireScope(ti, "lessons:read"); err != nil {
		return nil, listQuizMistakesOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, listQuizMistakesOutput{}, err
	}

	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, in.FolderPath, false, nil)
	if err != nil {
		return nil, listQuizMistakesOutput{}, err
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	items, err := s.store.MistakesInFolder(ctx, s.store.DB, folder.ID, limit)
	if err != nil {
		return nil, listQuizMistakesOutput{}, err
	}

	out := listQuizMistakesOutput{Count: len(items), Mistakes: make([]quizMistake, 0, len(items))}
	for _, it := range items {
		opts := it.Options
		if opts == nil {
			opts = []string{}
		}
		out.Mistakes = append(out.Mistakes, quizMistake{
			PageID:      it.PageID,
			FolderID:    it.FolderID,
			Filename:    it.Filename,
			Title:       it.Title,
			QID:         it.QID,
			Question:    it.Question,
			Options:     opts,
			AnswerIndex: it.AnswerIndex,
			LastAnswer:  it.LastAnswer,
			Attempts:    it.Attempts,
			Wrongs:      it.Wrongs,
			LastAt:      it.LastAt,
		})
	}

	s.log.Info("mcp_tool", "tool", "list_quiz_mistakes", "token_id", ti.UserID, "folder_id", folder.ID, "count", out.Count, "ip", mcpClientIP(req))
	return nil, out, nil
}

var errNoCourseRoot = errors.New("folder is not part of a course: no MISSION on it or on any ancestor; the human sets MISSION in the admin UI")

// folderRelPath 把文件夹转成相对 token 根的路径，空串表示根目录本身。
func folderRelPath(rootID, folderID int64, byID map[int64]db.Folder) string {
	if folderID == rootID {
		return ""
	}
	parts := make([]string, 0, 8)
	cur := folderID
	for depth := 0; depth < 64; depth++ {
		if cur == rootID || cur == 0 {
			break
		}
		f, ok := byID[cur]
		if !ok {
			return ""
		}
		parts = append(parts, f.Name)
		cur = f.ParentID
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, "/")
}

// courseRootOf 解析 folder_path 并往上找课程根；没有课程根时返回 errNoCourseRoot，
// 让 AI 明确知道「不是有目录就有课程」。
func (s *Server) courseRootOf(ctx context.Context, rootID int64, folderPath string) (*db.Folder, *db.Folder, *db.CourseMeta, error) {
	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, folderPath, false, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	root, err := s.store.CourseRootFor(ctx, s.store.DB, folder.ID)
	if errors.Is(err, db.ErrNotFound) {
		return folder, nil, nil, errNoCourseRoot
	}
	if err != nil {
		return folder, nil, nil, err
	}
	meta, err := s.store.CourseMeta(ctx, s.store.DB, root.ID)
	if err != nil {
		return folder, root, nil, err
	}
	return folder, root, meta, nil
}

func (s *Server) coursePath(ctx context.Context, rootID int64, folderID int64) string {
	folders, err := s.store.Folders(ctx, s.store.DB)
	if err != nil {
		return ""
	}
	byID := make(map[int64]db.Folder, len(folders))
	for _, f := range folders {
		byID[f.ID] = f
	}
	return folderRelPath(rootID, folderID, byID)
}

func mcpRecords(rows []db.LearningRecord) []courseRecord {
	out := make([]courseRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, courseRecord{ID: r.ID, Author: r.Author, Body: r.Body, CreatedAt: r.CreatedAt})
	}
	return out
}

func (s *Server) mcpGetCourseMeta(ctx context.Context, req *mcp.CallToolRequest, in getCourseMetaInput) (*mcp.CallToolResult, getCourseMetaOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, getCourseMetaOutput{}, err
	}
	if err := requireScope(ti, "folders:read"); err != nil {
		return nil, getCourseMetaOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, getCourseMetaOutput{}, err
	}

	folder, root, meta, err := s.courseRootOf(ctx, rootID, in.FolderPath)
	if err != nil {
		return nil, getCourseMetaOutput{}, err
	}
	records, err := s.store.LearningRecords(ctx, s.store.DB, root.ID, 5)
	if err != nil {
		return nil, getCourseMetaOutput{}, err
	}

	out := getCourseMetaOutput{
		FolderID:       folder.ID,
		FolderPath:     s.coursePath(ctx, rootID, folder.ID),
		CourseFolderID: root.ID,
		CoursePath:     s.coursePath(ctx, rootID, root.ID),
		Mission:        meta.Mission,
		Notes:          meta.Notes,
		NotesBy:        meta.NotesBy,
		UpdatedAt:      meta.UpdatedAt,
		Records:        mcpRecords(records),
	}
	s.log.Info("mcp_tool", "tool", "get_course_meta", "token_id", ti.UserID, "course_folder_id", root.ID, "ip", mcpClientIP(req))
	return nil, out, nil
}

func (s *Server) mcpSetCourseMeta(ctx context.Context, req *mcp.CallToolRequest, in setCourseMetaInput) (*mcp.CallToolResult, setCourseMetaOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, setCourseMetaOutput{}, err
	}
	if err := requireScope(ti, "folders:write"); err != nil {
		return nil, setCourseMetaOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, setCourseMetaOutput{}, err
	}
	// MISSION 是「你这门课要什么」，只能人写；AI 传了就整次调用失败。
	if in.Mission != nil {
		return nil, setCourseMetaOutput{}, errors.New("mission is human-only: only the human can set MISSION in the admin UI")
	}
	if utf8.RuneCountInString(in.Notes) > maxNotesRunes {
		return nil, setCourseMetaOutput{}, errors.New("notes are longer than 8000 characters")
	}

	_, root, _, err := s.courseRootOf(ctx, rootID, in.FolderPath)
	if err != nil {
		return nil, setCourseMetaOutput{}, err
	}

	now := time.Now().Unix()
	if err := s.store.SaveCourseNotes(ctx, s.store.DB, root.ID, in.Notes, db.AuthorAI, now); err != nil {
		return nil, setCourseMetaOutput{}, err
	}

	s.log.Info("mcp_tool", "tool", "set_course_meta", "token_id", ti.UserID, "course_folder_id", root.ID, "bytes", len(in.Notes), "ip", mcpClientIP(req))
	return nil, setCourseMetaOutput{
		Status:         "updated",
		CourseFolderID: root.ID,
		CoursePath:     s.coursePath(ctx, rootID, root.ID),
		Notes:          in.Notes,
		NotesBy:        db.AuthorAI,
		UpdatedAt:      now,
	}, nil
}

func (s *Server) mcpAppendLearningRecord(ctx context.Context, req *mcp.CallToolRequest, in appendLearningRecordInput) (*mcp.CallToolResult, appendLearningRecordOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, appendLearningRecordOutput{}, err
	}
	if err := requireScope(ti, "lessons:write"); err != nil {
		return nil, appendLearningRecordOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, appendLearningRecordOutput{}, err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return nil, appendLearningRecordOutput{}, errors.New("body is empty: nothing to record")
	}
	if utf8.RuneCountInString(body) > maxRecordRunes {
		return nil, appendLearningRecordOutput{}, errors.New("body is longer than 8000 characters")
	}

	_, root, _, err := s.courseRootOf(ctx, rootID, in.FolderPath)
	if err != nil {
		return nil, appendLearningRecordOutput{}, err
	}

	now := time.Now().Unix()
	id, err := s.store.InsertLearningRecord(ctx, s.store.DB, root.ID, db.AuthorAI, body, now)
	if err != nil {
		return nil, appendLearningRecordOutput{}, err
	}

	s.log.Info("mcp_tool", "tool", "append_learning_record", "token_id", ti.UserID, "course_folder_id", root.ID, "id", id, "ip", mcpClientIP(req))
	return nil, appendLearningRecordOutput{
		ID:             id,
		Author:         db.AuthorAI,
		CourseFolderID: root.ID,
		CoursePath:     s.coursePath(ctx, rootID, root.ID),
		CreatedAt:      now,
	}, nil
}

func (s *Server) mcpListLearningRecords(ctx context.Context, req *mcp.CallToolRequest, in listLearningRecordsInput) (*mcp.CallToolResult, listLearningRecordsOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, listLearningRecordsOutput{}, err
	}
	if err := requireScope(ti, "folders:read"); err != nil {
		return nil, listLearningRecordsOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, listLearningRecordsOutput{}, err
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	_, root, _, err := s.courseRootOf(ctx, rootID, in.FolderPath)
	if err != nil {
		return nil, listLearningRecordsOutput{}, err
	}
	rows, err := s.store.LearningRecords(ctx, s.store.DB, root.ID, limit)
	if err != nil {
		return nil, listLearningRecordsOutput{}, err
	}

	out := listLearningRecordsOutput{
		CourseFolderID: root.ID,
		CoursePath:     s.coursePath(ctx, rootID, root.ID),
		Count:          len(rows),
		Records:        mcpRecords(rows),
	}
	s.log.Info("mcp_tool", "tool", "list_learning_records", "token_id", ti.UserID, "course_folder_id", root.ID, "count", out.Count, "ip", mcpClientIP(req))
	return nil, out, nil
}

// mcpGetLessonGuide 是 L4：任何客户端都能把规范拿到手。
func (s *Server) mcpGetLessonGuide(ctx context.Context, req *mcp.CallToolRequest, in getLessonGuideInput) (*mcp.CallToolResult, getLessonGuideOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, getLessonGuideOutput{}, err
	}
	if err := requireScope(ti, "lessons:read"); err != nil {
		return nil, getLessonGuideOutput{}, err
	}
	s.log.Info("mcp_tool", "tool", "get_lesson_guide", "token_id", ti.UserID, "bytes", len(s.lessonGuide), "ip", mcpClientIP(req))
	return nil, getLessonGuideOutput{Guide: s.lessonGuide, URI: lessonGuideURI, Bytes: len(s.lessonGuide)}, nil
}

// mcpLessonForRevisions 解析路径并取出课件，同时要求 source=mcp：
// FR-12 明确「AI 只能查看和回滚自己上传的课件」。
func (s *Server) mcpLessonForRevisions(ctx context.Context, ti *sdkAuth.TokenInfo, rootID int64, folderPath, filename string) (*db.PageMeta, error) {
	name := strings.TrimSpace(filename)
	if !validFilename(name) {
		return nil, errors.New("invalid filename")
	}
	folder, err := s.resolveFolder(ctx, s.store.DB, rootID, folderPath, false, nil)
	if err != nil {
		return nil, err
	}
	meta, err := s.store.PageByFolderFilename(ctx, s.store.DB, folder.ID, name)
	if errors.Is(err, db.ErrNotFound) {
		return nil, errors.New("lesson not found")
	}
	if err != nil {
		return nil, err
	}
	if meta.Source != db.SourceMCP && !siteAdminToken(ti) {
		return nil, errors.New("this lesson was uploaded by the human; only a site-root token can inspect and restore lessons with source=mcp")
	}
	return meta, nil
}

func (s *Server) mcpListLessonRevisions(ctx context.Context, req *mcp.CallToolRequest, in listLessonRevisionsInput) (*mcp.CallToolResult, listLessonRevisionsOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, listLessonRevisionsOutput{}, err
	}
	if err := requireScope(ti, "lessons:read"); err != nil {
		return nil, listLessonRevisionsOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, listLessonRevisionsOutput{}, err
	}

	page, err := s.mcpLessonForRevisions(ctx, ti, rootID, in.FolderPath, in.Filename)
	if err != nil {
		return nil, listLessonRevisionsOutput{}, err
	}
	revs, err := s.store.Revisions(ctx, s.store.DB, page.ID, 20)
	if err != nil {
		return nil, listLessonRevisionsOutput{}, err
	}
	out := listLessonRevisionsOutput{
		PageID:   page.ID,
		Filename: page.Filename,
		Title:    page.Title,
		Items:    make([]lessonRevision, 0, len(revs)),
	}
	for _, rev := range revs {
		out.Items = append(out.Items, lessonRevision{ID: rev.ID, Title: rev.Title, Size: rev.Size, CreatedAt: rev.CreatedAt})
	}
	s.log.Info("mcp_tool", "tool", "list_lesson_revisions", "token_id", ti.UserID, "page_id", page.ID, "count", len(out.Items), "ip", mcpClientIP(req))
	return nil, out, nil
}

func (s *Server) mcpRestoreLessonRevision(ctx context.Context, req *mcp.CallToolRequest, in restoreLessonRevisionInput) (*mcp.CallToolResult, restoreLessonRevisionOutput, error) {
	ti, err := tokenInfo(req)
	if err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}
	if err := requireScope(ti, "lessons:write"); err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}
	rootID, err := tokenRootID(ti)
	if err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}

	page, err := s.mcpLessonForRevisions(ctx, ti, rootID, in.FolderPath, in.Filename)
	if err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}
	rev, html, err := s.store.RevisionWithHTML(ctx, s.store.DB, page.ID, in.RevisionID)
	if errors.Is(err, db.ErrNotFound) {
		return nil, restoreLessonRevisionOutput{}, errors.New("revision not found")
	}
	if err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}

	now := time.Now().Unix()
	if err := s.store.SnapshotPage(ctx, s.store.DB, page.ID, now); err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}
	if err := s.store.UpdatePageContent(ctx, s.store.DB, page.ID, rev.Title, html,
		content.BodyText(html), rev.Size, rev.SHA256, page.Source, now); err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}
	if _, err := s.store.TrimRevisions(ctx, s.store.DB, page.ID, maxRevisionsPerPage); err != nil {
		return nil, restoreLessonRevisionOutput{}, err
	}

	s.log.Info("mcp_tool", "tool", "restore_lesson_revision", "token_id", ti.UserID, "page_id", page.ID, "revision_id", rev.ID, "ip", mcpClientIP(req))
	return nil, restoreLessonRevisionOutput{
		Status:     "restored",
		PageID:     page.ID,
		Filename:   page.Filename,
		Title:      rev.Title,
		RevisionID: rev.ID,
		RestoredAt: now,
	}, nil
}
