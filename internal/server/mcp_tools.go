package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	Filename   string `json:"filename" jsonschema:"HTML filename to delete; only lessons with source=mcp can be deleted"`
}

type deleteLessonOutput struct {
	Status     string `json:"status"`
	PageID     string `json:"page_id"`
	FolderPath string `json:"folder_path"`
	Filename   string `json:"filename"`
}

type renameLessonInput struct {
	FolderPath  string `json:"folder_path" jsonschema:"folder path relative to the token root; empty means the token root"`
	Filename    string `json:"filename" jsonschema:"current HTML filename; only lessons with source=mcp can be renamed"`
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
	Filename     string `json:"filename" jsonschema:"HTML filename; only lessons with source=mcp can be moved"`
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
		Description: "Create a folder path if it does not exist. New folders inherit visibility and are private by default. upload_lesson can also create missing folders, so call this only when you need the folder before writing files.",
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
		Description: "Permanently delete one lesson. Only lessons with source=mcp can be deleted; lessons uploaded by the admin are refused. Call search_lessons or list_lessons first to confirm the file.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpDeleteLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "rename_lesson",
		Title:       "Rename lesson",
		Description: "Rename a lesson file inside the same folder. Only lessons with source=mcp can be renamed. The new filename must not collide with an existing file in that folder.",
		Annotations: &mcp.ToolAnnotations{
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(false),
			DestructiveHint: boolPtr(true),
		},
	}, s.mcpRenameLesson)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "move_lesson",
		Title:       "Move lesson",
		Description: "Move a lesson to another folder under the token root, creating missing folders when allowed. Only lessons with source=mcp can be moved. Destination must not already contain the same filename.",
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

	status, meta, err := s.ingestPage(ctx, tx, folder.ID, in.Filename, raw, prep, sort, db.SourceMCP)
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
		URL:             s.cfg.Origin + pageURL(meta.FolderID, meta.Filename),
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
		status, meta, err := s.ingestPage(ctx, tx, folder.ID, f.Filename, []byte(f.HTML), preps[i], sorts[i], db.SourceMCP)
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
			URL:       s.cfg.Origin + pageURL(p.FolderID, p.Filename),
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
			URL:        s.cfg.Origin + pageURL(p.FolderID, p.Filename),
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

func requireMCPLesson(p *db.PageMeta) error {
	if p.Source != db.SourceMCP {
		return fmt.Errorf("lesson %q was uploaded by %s; MCP can only modify lessons with source=mcp", p.Filename, p.Source)
	}
	return nil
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
	if err := requireMCPLesson(p); err != nil {
		return nil, deleteLessonOutput{}, err
	}
	if err := s.store.DeletePage(ctx, s.store.DB, p.ID); err != nil {
		return nil, deleteLessonOutput{}, err
	}

	out := deleteLessonOutput{
		Status:     "deleted",
		PageID:     p.ID,
		FolderPath: strings.Trim(strings.TrimSpace(in.FolderPath), "/"),
		Filename:   p.Filename,
	}
	s.log.Info("mcp_tool", "tool", "delete_lesson", "token_id", ti.UserID, "page_id", p.ID, "filename", p.Filename, "ip", mcpClientIP(req))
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
	if err := requireMCPLesson(p); err != nil {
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
		URL:         s.cfg.Origin + pageURL(folder.ID, filename),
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
	if err := requireMCPLesson(p); err != nil {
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
		URL:             s.cfg.Origin + pageURL(dest.ID, p.Filename),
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
