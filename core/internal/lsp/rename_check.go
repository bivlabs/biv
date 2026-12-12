package lsp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const renameCheckMax = 10 * time.Second

const renameFolderEntries = 4096

type RenameBreak struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type RenameCheck struct {
	manager   *Manager
	server    string
	old, new  string
	paths     []string
	before    map[string][]renameError
	unchecked []string
}

type renameError struct {
	line    int
	message string
}

func (c *CodeMap) RenameBaseline(ctx context.Context, workspace string, plan Renaming, request RenameRequest) *RenameCheck {
	check := &RenameCheck{manager: c.manager, server: plan.ServerID, old: renameBare(request.Name),
		new: renameBare(request.NewName), before: map[string][]renameError{}}
	check.paths, check.unchecked = renameCheckFiles(c.manager, workspace, plan)
	ctx, cancel := context.WithTimeout(ctx, renameCheckMax)
	defer cancel()
	for _, path := range check.paths {
		if errs, ok := check.errors(ctx, path); ok {
			check.before[path] = errs
		}
	}
	return check
}

func (c *RenameCheck) After(ctx context.Context) (broken []RenameBreak, unchecked []string) {
	unchecked = slices.Clone(c.unchecked)
	ctx, cancel := context.WithTimeout(ctx, renameCheckMax)
	defer cancel()
	for _, path := range c.paths {
		before, ok := c.before[path]
		if ok && c.manager.renameResend(ctx, c.server, path) != nil {
			ok = false
		}
		var after []renameError
		if ok {
			after, ok = c.errors(ctx, path)
		}
		if !ok {
			unchecked = append(unchecked, path)
			continue
		}
		newly, unsure := renameCompare(before, after, c.old, c.new)
		for _, e := range newly {
			broken = append(broken, RenameBreak{Path: path, Line: e.line, Message: e.message})
		}
		for _, line := range unsure {
			unchecked = append(unchecked, fmt.Sprintf("%s:%d", path, line))
		}
	}
	return broken, unchecked
}

func (c *RenameCheck) errors(ctx context.Context, path string) ([]renameError, bool) {
	result, err := c.manager.Query(ctx, c.server, QueryRequest{Method: "diagnostics", Path: path})
	if err != nil || result.VersionStatus != "matched" || result.Loading {
		return nil, false
	}
	errs, err := renameErrors(result)
	return errs, err == nil
}

func renameErrors(result Result) ([]renameError, error) {
	items, err := diagnosticItems(result)
	if err != nil {
		return nil, err
	}
	errs := []renameError{}
	for _, item := range items {
		if message, ok := strings.CutPrefix(item.label, "error: "); ok && item.start != nil {
			errs = append(errs, renameError{line: item.start.Line + 1, message: message})
		}
	}
	return errs, nil
}

func renameCompare(before, after []renameError, old, new string) (newly []renameError, unsure []int) {
	name := regexp.MustCompile(`\b` + regexp.QuoteMeta(old) + `\b`)
	left := map[renameError]int{}
	for _, e := range before {
		e.message = name.ReplaceAllLiteralString(e.message, new)
		left[e]++
	}
	var unmatched []renameError
	for _, e := range after {
		if left[e] > 0 {
			left[e]--
			continue
		}
		unmatched = append(unmatched, e)
	}
	for _, e := range unmatched {
		changed := false
		for b, n := range left {
			if n > 0 && (b.line == e.line || b.message == e.message) {
				changed = true
				break
			}
		}
		switch {
		case !changed:
			newly = append(newly, e)
		case !slices.Contains(unsure, e.line):
			unsure = append(unsure, e.line)
		}
	}
	return newly, unsure
}

func renameCheckFiles(m *Manager, workspace string, plan Renaming) (paths, unchecked []string) {
	id := plan.ServerID
	captured := make([]string, 0, len(plan.Documents))
	for _, doc := range plan.Documents {
		captured = append(captured, doc.Path)
	}
	room := maxDocuments - len(captured)
	for _, file := range plan.Candidate.Files {
		if path := filepath.Clean(file.Path); !slices.Contains(paths, path) && !slices.Contains(unchecked, path) {
			if len(paths) == maxDiagnosed {
				unchecked = append(unchecked, path)
			} else {
				paths = append(paths, path)
			}
		}
	}
	server, err := m.Snapshot(id)
	root, rootErr := os.OpenRoot(workspace)
	if err != nil || rootErr != nil {
		return paths, unchecked
	}
	defer root.Close()
	var folders []string
	for _, path := range paths {
		if dir := filepath.Dir(path); !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
	}
	for _, dir := range folders {
		folder, err := root.Open(dir)
		if err != nil {
			continue
		}
		entries, _ := folder.ReadDir(renameFolderEntries)
		folder.Close()
		slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if len(paths) == maxDiagnosed {
				return paths, unchecked
			}
			if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), ".") || slices.Contains(paths, path) ||
				!ServesExtension(server.Request, strings.ToLower(filepath.Ext(path))) {
				continue
			}
			if !slices.Contains(captured, path) {
				if room == 0 {
					return paths, unchecked
				}
				room--
			}
			paths = append(paths, path)
		}
	}
	return paths, unchecked
}

func (m *Manager) renameResend(ctx context.Context, id, path string) error {
	s, err := m.find(id)
	if err != nil {
		return err
	}
	select {
	case s.queryGate <- struct{}{}:
		defer func() { <-s.queryGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	data, err := s.readDocument(ctx, path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	d := s.docs[fileURI(filepath.Join(s.workspace, path))]
	same := d != nil && d.text == string(data)
	full, incremental := s.openClose && s.syncKind != 0, s.syncKind == 2
	s.mu.Unlock()
	if !same || !full {
		_, err := s.syncDocument(ctx, path, data)
		return err
	}
	s.mu.Lock()
	previous := *d
	d.version++
	d.diag = nil
	version, text := d.version, d.text
	s.mu.Unlock()
	type change struct {
		Range *textRange `json:"range,omitempty"`
		Text  string     `json:"text"`
	}
	update := change{Text: text}
	if incremental {
		update.Range = &textRange{End: endPosition(text)}
	}
	err = s.notify(ctx, "textDocument/didChange", struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
		} `json:"textDocument"`
		ContentChanges []change `json:"contentChanges"`
	}{TextDocument: struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
	}{d.uri, version}, ContentChanges: []change{update}})
	if err != nil {
		s.mu.Lock()
		d.version, d.diag = previous.version, previous.diag
		s.mu.Unlock()
	}
	return err
}

func renameBare(name string) string { return name[strings.LastIndex(name, ".")+1:] }
