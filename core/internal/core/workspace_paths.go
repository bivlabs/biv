package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/sessions"
	"github.com/bivlabs/biv/core/internal/tools"
)

const (
	DefaultWorkspacePaths = 20
	MaxWorkspacePaths     = 1000
	workspacePathScan     = 200000
)

type WorkspacePath struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

type WorkspacePathQuery struct {
	Query  string
	Folder bool
	Dir    string
	Prefix string
	Limit  int
}

func (e *Engine) WorkspacePaths(ctx context.Context, workspace string, query WorkspacePathQuery) ([]WorkspacePath, error) {
	if !sessions.ValidLabelWorkspace(workspace) || query.Limit < 1 || query.Limit > MaxWorkspacePaths {
		return nil, ErrInvalid
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	info, err := os.Stat(workspace)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: workspace does not exist", ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: workspace is not a directory", ErrInvalid)
	}
	if query.Folder {
		return folderPaths(workspace, query)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	paths, err := gitWorkspacePaths(ctx, workspace)
	if err != nil {
		if paths, err = walkWorkspacePaths(ctx, workspace); err != nil {
			return nil, err
		}
	}
	return rankWorkspacePaths(paths, query.Query, query.Limit), nil
}

func folderPaths(workspace string, query WorkspacePathQuery) ([]WorkspacePath, error) {
	dir := path.Clean(filepath.ToSlash(query.Dir))
	if dir != "." && !filepath.IsLocal(dir) {
		return nil, fmt.Errorf("%w: dir must be a folder inside the workspace", ErrInvalid)
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(workspace, filepath.FromSlash(dir)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: folder does not exist", ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if rel, err := filepath.Rel(root, target); err != nil || rel != "." && !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("%w: dir must be a folder inside the workspace", ErrInvalid)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	prefix := strings.ToLower(query.Prefix)
	var paths []WorkspacePath
	for _, entry := range entries {
		if !strings.HasPrefix(strings.ToLower(entry.Name()), prefix) {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&fs.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(target, entry.Name())); err == nil {
				isDir = info.IsDir()
			}
		}
		paths = append(paths, WorkspacePath{Path: path.Join(dir, entry.Name()), Dir: isDir})
	}
	slices.SortFunc(paths, func(a, b WorkspacePath) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	return paths[:min(len(paths), query.Limit)], nil
}

func gitWorkspacePaths(ctx context.Context, workspace string) ([]WorkspacePath, error) {
	files, err := tools.GitFiles(ctx, workspace)
	if err != nil {
		return nil, err
	}
	folders := map[string]bool{}
	var paths []WorkspacePath
	for _, file := range files {
		if len(paths) >= workspacePathScan {
			break
		}
		paths = append(paths, WorkspacePath{Path: file})
		for dir := path.Dir(file); dir != "." && !folders[dir]; dir = path.Dir(dir) {
			folders[dir] = true
			paths = append(paths, WorkspacePath{Path: dir, Dir: true})
		}
	}
	return paths, nil
}

func walkWorkspacePaths(ctx context.Context, workspace string) ([]WorkspacePath, error) {
	var paths []WorkspacePath
	err := filepath.WalkDir(workspace, func(full string, entry fs.DirEntry, err error) error {
		if full == workspace {
			return err
		}
		if err != nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(workspace, full)
		if err != nil {
			return err
		}
		paths = append(paths, WorkspacePath{Path: filepath.ToSlash(rel), Dir: entry.IsDir()})
		if len(paths) >= workspacePathScan {
			return filepath.SkipAll
		}
		return nil
	})
	return paths, err
}

func workspacePathScore(entry WorkspacePath, query string) int {
	if query == "" {
		return 1
	}
	query = strings.ToLower(query)
	name, full := strings.ToLower(path.Base(entry.Path)), strings.ToLower(entry.Path)
	if entry.Dir {
		full += "/"
	}
	score := 0
	switch {
	case name == query:
		score = 100
	case strings.HasPrefix(name, query):
		score = 80
	case strings.Contains(name, query):
		score = 50
	case strings.Contains(full, query):
		score = 30
	}
	if entry.Dir && score > 0 {
		score += 10
	}
	return score
}

func rankWorkspacePaths(paths []WorkspacePath, query string, limit int) []WorkspacePath {
	type ranked struct {
		WorkspacePath
		score, depth int
	}
	var candidates []ranked
	for _, entry := range paths {
		if score := workspacePathScore(entry, query); score > 0 {
			candidates = append(candidates, ranked{entry, score, strings.Count(entry.Path, "/")})
		}
	}
	slices.SortFunc(candidates, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.depth, b.depth),
			cmp.Compare(len(a.Path), len(b.Path)), strings.Compare(a.Path, b.Path))
	})
	result := make([]WorkspacePath, 0, min(limit, len(candidates)))
	for _, candidate := range candidates[:min(limit, len(candidates))] {
		result = append(result, candidate.WorkspacePath)
	}
	return result
}
