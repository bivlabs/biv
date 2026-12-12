package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	RenameNotFound  = "not_found"
	RenameAmbiguous = "ambiguous"
	RenameRefused   = "refused"
)

const RenameByText = "rename_by_text"

type RenameRequest struct {
	Name    string `json:"name"`
	NewName string `json:"new_name"`
	Within  string `json:"within,omitempty"`
}

type Renaming struct {
	State        string
	Fallback     string
	Reason       string
	Declarations []string
	ServerID     string
	Documents    []DocumentSnapshot
	Candidate    EditCandidate
}

type renameSource struct {
	path     string
	language string
	serves   func(ext string) bool
	query    func(context.Context, QueryRequest) (Result, error)
}

var errRenameLoading = errors.New("it is still reading the project, so its answer may miss a place; try again in a moment")

func (s renameSource) failed(err error) error {
	return fmt.Errorf("the %s language server: %w", s.language, err)
}

func (s renameSource) answer(ctx context.Context, q QueryRequest) (Result, error) {
	result, err := s.query(ctx, q)
	if err == nil && result.Loading {
		err = errRenameLoading
	}
	return result, err
}

type renameDeclaration struct {
	source int
	path   string
	start  position
}

func (c *CodeMap) PlanRename(ctx context.Context, workspace string, files map[string]string, useMap bool, servers []string, request RenameRequest) (Renaming, error) {
	if !validName(request.Name) || !validName(request.NewName) || request.Within != "" && !filepath.IsLocal(request.Within) {
		return Renaming{}, fmt.Errorf("%w: rename needs a name, a new name and a workspace-relative within", ErrInvalid)
	}
	return renamePlan(ctx, workspace, files, c.renameSources(workspace, files, useMap, servers), request)
}

func renamePlan(ctx context.Context, workspace string, files map[string]string, sources []renameSource, request RenameRequest) (Renaming, error) {
	within := path.Clean(filepath.ToSlash(request.Within))
	if len(sources) == 0 {
		return Renaming{State: RenameRefused, Reason: "no language server answers for this project's files"}, nil
	}
	answers, err := openAnswerFiles(workspace)
	if err != nil {
		return Renaming{}, err
	}
	defer answers.root.Close()
	var found []renameDeclaration
	var notOwn []string
	var failures []error
	for i, source := range sources {
		result, err := source.answer(ctx, QueryRequest{Method: "symbols", Path: source.path, Name: request.Name})
		var items []answerItem
		if err == nil {
			items, err = symbolItems(result.Payload, request.Name)
		}
		if err != nil {
			failures = append(failures, source.failed(err))
			continue
		}
		for _, item := range items {
			name := answers.path(item.uri)
			if item.start == nil || !filepath.IsLocal(name) ||
				request.Within != "" && within != "." && name != within && !strings.HasPrefix(filepath.ToSlash(name), within+"/") ||
				slices.ContainsFunc(found, func(d renameDeclaration) bool { return d.path == name && d.start == *item.start }) {
				continue
			}
			if why := answers.notOwn(name); why != "" {
				if place := name + why; !slices.Contains(notOwn, place) {
					notOwn = append(notOwn, place)
				}
				continue
			}
			found = append(found, renameDeclaration{source: i, path: name, start: *item.start})
		}
	}
	if err := ctx.Err(); err != nil {
		return Renaming{}, err
	}
	if len(failures) != 0 {
		return Renaming{State: RenameRefused, Reason: errors.Join(failures...).Error()}, nil
	}
	if len(found) == 0 && len(notOwn) != 0 {
		return Renaming{State: RenameRefused, Reason: fmt.Sprintf("%s is declared only in %s, and Biv renames only the project's own code",
			request.Name, strings.Join(notOwn, "; "))}, nil
	}
	if len(found) != 1 {
		plan := Renaming{State: RenameNotFound, Declarations: []string{}}
		for _, d := range found {
			plan.Declarations = append(plan.Declarations, fmt.Sprintf("%s:%d:%d", d.path, d.start.Line+1, d.start.Character+1))
		}
		slices.Sort(plan.Declarations)
		if len(found) > 1 {
			plan.State = RenameAmbiguous
		}
		for ext := range files {
			if len(found) == 0 && !slices.ContainsFunc(sources, func(s renameSource) bool { return s.serves(ext) }) {
				plan.Fallback = RenameByText
			}
		}
		return plan, nil
	}
	return renameDeclared(ctx, sources[found[0].source], answers, found[0], request)
}

func renameDeclared(ctx context.Context, source renameSource, answers *answerFiles, d renameDeclaration, request RenameRequest) (Renaming, error) {
	at := answers.namePosition(d.path, d.start, request.Name[strings.LastIndex(request.Name, ".")+1:])
	refused := func(err error) (Renaming, error) {
		if ctx.Err() != nil {
			return Renaming{}, ctx.Err()
		}
		return Renaming{State: RenameRefused, Reason: err.Error()}, nil
	}
	result, err := source.answer(ctx, QueryRequest{Method: "references", Path: d.path, Line: at.Line, Character: at.Character,
		IncludeDeclaration: true})
	var uses []answerItem
	if err == nil {
		uses, err = locationItems(result.Payload)
	}
	if err != nil {
		return refused(source.failed(err))
	}
	var documents []string
	for _, use := range uses {
		if name := answers.path(use.uri); filepath.IsLocal(name) && name != d.path && !slices.Contains(documents, name) {
			documents = append(documents, name)
		}
	}
	slices.Sort(documents)
	rename := func() (Result, error) {
		return source.answer(ctx, QueryRequest{Method: "rename", Path: d.path, Line: at.Line, Character: at.Character,
			NewName: request.NewName, Documents: documents})
	}
	result, err = rename()
	if err == nil && len(result.Candidates) == 1 && !result.Candidates[0].Available {
		if more := renameUncaptured(result.Payload, answers, d.path, documents); len(more) != 0 {
			documents = slices.Sorted(slices.Values(append(documents, more...)))
			result, err = rename()
		}
	}
	if err != nil {
		return refused(source.failed(err))
	}
	if len(result.Candidates) != 1 {
		return refused(fmt.Errorf("%w: the server proposed %d renames", ErrUnsupported, len(result.Candidates)))
	}
	candidate := result.Candidates[0]
	if !candidate.Available {
		return refused(errors.New(candidate.Reason))
	}
	for _, file := range candidate.Files {
		if why := answers.notOwn(file.Path); why != "" {
			return refused(fmt.Errorf("the rename would also change %s%s, and Biv renames only the project's own code", file.Path, why))
		}
	}
	return Renaming{ServerID: result.ServerID, Documents: result.Documents, Candidate: candidate}, nil
}

func renameUncaptured(payload json.RawMessage, answers *answerFiles, declared string, documents []string) []string {
	var edit struct {
		Changes         map[string]json.RawMessage `json:"changes"`
		DocumentChanges []struct {
			TextDocument *struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
		} `json:"documentChanges"`
	}
	if json.Unmarshal(payload, &edit) != nil {
		return nil
	}
	uris := slices.Collect(maps.Keys(edit.Changes))
	for _, change := range edit.DocumentChanges {
		if change.TextDocument != nil {
			uris = append(uris, change.TextDocument.URI)
		}
	}
	var more []string
	for _, uri := range uris {
		if name := answers.path(uri); filepath.IsLocal(name) && name != declared && !slices.Contains(documents, name) &&
			!slices.Contains(more, name) {
			more = append(more, name)
		}
	}
	return more
}

const renameHeaderLines = 20

func (f *answerFiles) notOwn(name string) string {
	for _, dir := range strings.Split(filepath.ToSlash(filepath.Dir(name)), "/") {
		if dir == "vendor" || dir == "node_modules" {
			return " (an installed dependency under " + dir + "/)"
		}
	}
	lines := f.lines(name)
	for _, line := range lines[:min(len(lines), renameHeaderLines)] {
		if strings.Contains(line, "@generated") ||
			strings.Contains(strings.ToLower(line), "generated") && strings.Contains(line, "DO NOT EDIT") {
			return " (generated code, marked not to be edited)"
		}
	}
	return ""
}

func (c *CodeMap) renameSources(workspace string, files map[string]string, useMap bool, servers []string) []renameSource {
	var sources []renameSource
	first := func(serves func(string) bool) (string, bool) {
		for _, ext := range slices.Sorted(maps.Keys(files)) {
			if serves(ext) {
				return files[ext], true
			}
		}
		return "", false
	}
	for _, language := range c.config.Languages {
		if _, err := c.config.Find(language.Server); !useMap || err != nil {
			continue
		}
		serves := func(ext string) bool { return language.LanguageIDs[ext] != "" }
		if file, ok := first(serves); ok {
			sources = append(sources, renameSource{path: file, language: language.Name, serves: serves, query: func(ctx context.Context, q QueryRequest) (Result, error) {
				return c.Query(ctx, workspace, q)
			}})
		}
	}
	for _, id := range servers {
		server, err := c.manager.Snapshot(id)
		if err != nil || server.State != "running" || server.Request.Workspace != workspace {
			continue
		}
		serves := func(ext string) bool { return ServesExtension(server.Request, ext) }
		if file, ok := first(serves); ok {
			sources = append(sources, renameSource{path: file, language: server.Request.LanguageID, serves: serves, query: func(ctx context.Context, q QueryRequest) (Result, error) {
				return c.manager.Query(ctx, id, q)
			}})
		}
	}
	return sources
}

func ServesExtension(server StartRequest, ext string) bool {
	if server.LanguageIDs[ext] != "" {
		return true
	}
	for _, language := range DefaultLanguages {
		if language.LanguageIDs[ext] == server.LanguageID && server.LanguageID != "" {
			return true
		}
	}
	return false
}

func SourceFiles(ctx context.Context, workspace string, limit int) (map[string]string, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(map[string]string)
	dirs := []string{"."}
	for len(dirs) != 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := dirs[0]
		dirs = dirs[1:]
		opened, err := root.Open(dir)
		if err != nil {
			return files, err
		}
		entries, err := opened.ReadDir(limit + 1)
		opened.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return files, err
		}
		for _, entry := range entries {
			if limit == 0 {
				return files, ErrLimit
			}
			limit--
			name := entry.Name()
			switch {
			case strings.HasPrefix(name, "."):
			case entry.IsDir():
				switch name {
				case "node_modules", "target", "venv", "__pycache__", "vendor":
				default:
					dirs = append(dirs, filepath.Join(dir, name))
				}
			case entry.Type().IsRegular():
				ext := strings.ToLower(filepath.Ext(name))
				if _, seen := files[ext]; !seen {
					files[ext] = filepath.Join(dir, name)
				}
			}
		}
	}
	return files, nil
}
