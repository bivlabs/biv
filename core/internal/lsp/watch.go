package lsp

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxWatchedFiles  = 20000
	watchedBatchSize = 500
	maxTouchedFiles  = 32
)

const (
	fileCreated = 1
	fileChanged = 2
	fileDeleted = 3
)

type fileStamp struct {
	size    int64
	modTime int64
}

type watchedChange struct {
	URI  string `json:"uri"`
	Type int    `json:"type"`
}

func skipWatched(name string) bool {
	switch name {
	case "node_modules", "__pycache__", "target", "venv":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func (s *session) scanWorkspace() (map[string]fileStamp, bool) {
	stamps := make(map[string]fileStamp)
	complete := true
	_ = fs.WalkDir(s.root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case entry.IsDir():
			if name != "." && skipWatched(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		case !entry.Type().IsRegular():
			return nil
		case len(stamps) == maxWatchedFiles:
			complete = false
			return fs.SkipAll
		}
		if info, err := entry.Info(); err == nil {
			stamps[filepath.FromSlash(name)] = fileStamp{info.Size(), info.ModTime().UnixNano()}
		}
		return nil
	})
	return stamps, complete
}

func (s *session) recordWorkspace() {
	stamps, complete := s.scanWorkspace()
	s.mu.Lock()
	s.stamps, s.stampsComplete = stamps, complete
	s.mu.Unlock()
}

func (s *session) syncWorkspace(ctx context.Context) error {
	s.mu.Lock()
	open := make([]*document, 0, len(s.docs))
	for _, d := range s.docs {
		open = append(open, d)
	}
	previous, wasComplete := s.stamps, s.stampsComplete
	s.mu.Unlock()
	slices.SortFunc(open, func(a, b *document) int { return strings.Compare(a.path, b.path) })
	var changes []watchedChange
	handled := make(map[string]bool, len(open))
	for _, d := range open {
		handled[d.path] = true
		data, err := s.readDocument(ctx, d.path)
		switch {
		case err == nil:
			if _, err := s.syncDocument(ctx, d.path, data); err != nil && !errors.Is(err, ErrUnsupported) {
				return err
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := s.closeDocument(ctx, d); err != nil {
				return err
			}
			changes = append(changes, watchedChange{d.uri, fileDeleted})
		case ctx.Err() != nil:
			return ctx.Err()
		}
	}
	stamps, complete := s.scanWorkspace()
	var touch []string
	if previous != nil && wasComplete && complete {
		uri := func(path string) string { return fileURI(filepath.Join(s.workspace, path)) }
		for path, stamp := range stamps {
			if handled[path] {
				continue
			}
			kind := 0
			if old, ok := previous[path]; !ok {
				kind = fileCreated
			} else if old != stamp {
				kind = fileChanged
			}
			if kind == 0 {
				continue
			}
			changes = append(changes, watchedChange{uri(path), kind})
			if _, ok := s.record.Request.LanguageIDs[strings.ToLower(filepath.Ext(path))]; ok {
				touch = append(touch, path)
			}
		}
		for path := range previous {
			if _, ok := stamps[path]; !ok && !handled[path] {
				changes = append(changes, watchedChange{uri(path), fileDeleted})
			}
		}
	}
	slices.SortFunc(changes, func(a, b watchedChange) int { return strings.Compare(a.URI, b.URI) })
	for start := 0; start < len(changes); start += watchedBatchSize {
		if err := s.notify(ctx, "workspace/didChangeWatchedFiles", struct {
			Changes []watchedChange `json:"changes"`
		}{changes[start:min(start+watchedBatchSize, len(changes))]}); err != nil {
			return err
		}
	}
	slices.Sort(touch)
	for _, path := range touch[:min(len(touch), maxTouchedFiles)] {
		if err := s.touchDocument(ctx, path); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.stamps, s.stampsComplete = stamps, complete
	s.mu.Unlock()
	return nil
}

func (s *session) touchDocument(ctx context.Context, path string) error {
	s.mu.Lock()
	openClose := s.openClose
	s.mu.Unlock()
	if !openClose {
		return nil
	}
	data, err := s.readDocument(ctx, path)
	if err != nil {
		return ctx.Err()
	}
	uri := fileURI(filepath.Join(s.workspace, path))
	type item struct {
		URI        string `json:"uri"`
		LanguageID string `json:"languageId"`
		Version    int    `json:"version"`
		Text       string `json:"text"`
	}
	if err := s.notify(ctx, "textDocument/didOpen", struct {
		TextDocument item `json:"textDocument"`
	}{item{uri, s.record.Request.LanguageIDs[strings.ToLower(filepath.Ext(path))], 1, string(data)}}); err != nil {
		return err
	}
	return s.notify(ctx, "textDocument/didClose", struct {
		TextDocument textDocumentID `json:"textDocument"`
	}{textDocumentID{uri}})
}

func (s *session) closeDocument(ctx context.Context, d *document) error {
	if err := s.notify(ctx, "textDocument/didClose", struct {
		TextDocument textDocumentID `json:"textDocument"`
	}{textDocumentID{d.uri}}); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.docs, d.uri)
	s.mu.Unlock()
	return nil
}
