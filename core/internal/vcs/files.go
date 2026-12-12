package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	fileLimit     = 50_000_000
	newFilesLimit = 200_000_000
)

type selection struct {
	files, untracked, left []string
}

type fileScope int

const (
	receiptPaths fileScope = iota
	personSnapshot
)

func names(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return strings.Join(paths, "\x00") + "\x00"
}

func unique(paths []string) []string { slices.Sort(paths); return slices.Compact(paths) }

func (g git) selectFiles(ctx context.Context, written []string, scope fileScope) (selection, error) {
	var sel selection
	owned := make(map[string]bool)
	var paths []string
	for _, p := range written {
		if !filepath.IsLocal(p) || filepath.ToSlash(filepath.Clean(p)) != p || strings.ContainsRune(p, '\x00') {
			return sel, fmt.Errorf("invalid repository-relative path %q", p)
		}
		owned[p] = true
		separate, err := g.separateTree(p)
		if err != nil {
			return sel, err
		}
		if separate {
			sel.left = append(sel.left, p)
		} else {
			paths = append(paths, "./"+p)
		}
	}
	if len(paths) > 0 {
		out, err := g.input(ctx, names(paths), "check-ignore", "-z", "--stdin")
		if err != nil && !exited(err, 1) {
			return sel, err
		}
		for _, p := range records(out) {
			sel.left = append(sel.left, strings.TrimPrefix(p, "./"))
		}
	}
	out, err := g.run(ctx, "ls-files", "--others", "--ignored", "--exclude=.env*", "-z")
	if err != nil {
		return sel, err
	}
	for _, p := range records(out) {
		if scope != receiptPaths || owned[p] {
			sel.left = append(sel.left, p)
		}
	}
	out, err = g.run(ctx, "status", "--porcelain=v2", "--no-renames", "--untracked-files=all", "--ignore-submodules=none", "-z")
	if err != nil {
		return sel, err
	}
	var total int64
	omit := map[string]bool{}
	for _, row := range records(out) {
		var p string
		var untracked, gitlink, pointer, dirty bool
		switch {
		case strings.HasPrefix(row, "? "):
			p = strings.TrimSuffix(row[2:], "/")
			untracked = true
		case strings.HasPrefix(row, "1 "):
			f := strings.SplitN(row, " ", 9)
			if len(f) != 9 || len(f[2]) != 4 {
				return sel, errors.New("invalid Git status record")
			}
			p = f[8]
			if scope == personSnapshot && f[1][0] != '.' {
				omit[p] = true
				continue
			}
			gitlink = f[2][0] == 'S' && f[3] == "160000"
			pointer = f[2][1] == 'C' || f[1][0] != '.'
			dirty = f[2][2:] != ".."
		default:
			return sel, errors.New("save points paused: unresolved index entries")
		}
		if scope == receiptPaths && !owned[p] {
			continue
		}
		if slices.ContainsFunc(strings.Split(filepath.Dir(p), "/"), func(part string) bool {
			return strings.EqualFold(part, ".biv-staging")
		}) {
			sel.left = append(sel.left, p)
			continue
		}
		info, e := os.Lstat(filepath.Join(g.dir, filepath.FromSlash(p)))
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return sel, e
		}
		secret := false
		for _, part := range strings.Split(p, "/") {
			if strings.HasPrefix(strings.ToLower(part), ".env") {
				secret = true
				break
			}
		}
		switch {
		case secret:
			sel.left = append(sel.left, p)
			continue
		case info != nil && info.IsDir():
			if !gitlink || dirty {
				sel.left = append(sel.left, p)
			}
			if !gitlink || !pointer {
				continue
			}
		case info != nil && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0:
			sel.left = append(sel.left, p)
			continue
		case info != nil && info.Size() > fileLimit:
			sel.left = append(sel.left, p)
			continue
		case untracked && info != nil:
			total += info.Size()
			sel.untracked = append(sel.untracked, p)
		}
		sel.files = append(sel.files, p)
	}
	if total > newFilesLimit {
		for _, p := range sel.untracked {
			omit[p] = true
		}
	}
	if !g.lfs && len(sel.files) > 0 {
		out, err := g.input(ctx, names(sel.files), "check-attr", "-z", "--stdin", "filter")
		if err != nil {
			return sel, err
		}
		fields := records(out)
		for i := 0; i < len(fields); i += 3 {
			if i+2 >= len(fields) {
				return sel, errors.New("invalid Git attribute record")
			}
			if fields[i+2] == "lfs" {
				omit[fields[i]] = true
			}
		}
	}
	for p := range omit {
		sel.left = append(sel.left, p)
	}
	drop := func(p string) bool { return omit[p] }
	sel.files = unique(slices.DeleteFunc(sel.files, drop))
	sel.untracked = slices.DeleteFunc(sel.untracked, drop)
	sel.left = unique(sel.left)
	return sel, nil
}

func (g git) separateTree(path string) (bool, error) {
	dir := g.dir
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		st, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return false, err
		}
		if !st.IsDir() {
			return true, nil
		}
		_, err = os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func FolderPath(root, workspace, file string) string {
	dir, err := filepath.EvalSymlinks(workspace)
	if root == "" || err != nil {
		return file
	}
	path, err := filepath.Rel(dir, filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return file
	}
	return path
}
