package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type textRange struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

type document struct {
	uri          string
	path         string
	text         string
	hash         string
	version      int
	diag         *diagnostic
	changed      chan struct{}
	opened, used uint64
}

type textDocumentID struct {
	URI string `json:"uri"`
}

func (s *session) readDocument(ctx context.Context, path string) (_ []byte, err error) {
	if !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path || !utf8.ValidString(path) {
		return nil, fmt.Errorf("%w: expected a clean local relative file path", ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := os.Stat(s.record.Request.Workspace)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(s.rootInfo, current) {
		return nil, fmt.Errorf("%w: workspace directory identity changed", ErrConflict)
	}
	data, err := readRegular(s.root, path)
	if err != nil {
		return nil, err
	}
	return data, ctx.Err()
}

func readRegular(root *os.Root, path string) (_ []byte, err error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: document is not a regular file", ErrInvalid)
	}
	if info.Size() > maxDocument {
		return nil, fmt.Errorf("%w: document exceeds 1 MiB", ErrLimit)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxDocument+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDocument {
		return nil, fmt.Errorf("%w: document exceeds 1 MiB", ErrLimit)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: document is not UTF-8", ErrInvalid)
	}
	return data, nil
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func positionOffset(text string, target position) (int, error) {
	if target.Line < 0 || target.Character < 0 {
		return 0, ErrInvalid
	}
	p := position{}
	for offset := 0; ; {
		if p == target {
			return offset, nil
		}
		if offset == len(text) || p.Line > target.Line ||
			p.Line == target.Line && p.Character > target.Character {
			return 0, fmt.Errorf("%w: position outside UTF-16 character boundary", ErrInvalid)
		}
		r, size := utf8.DecodeRuneInString(text[offset:])
		switch r {
		case '\r', '\n':
			if p.Line == target.Line {
				return 0, fmt.Errorf("%w: character beyond line end", ErrInvalid)
			}
			if r == '\r' && offset+1 < len(text) && text[offset+1] == '\n' {
				size++
			}
			p.Line++
			p.Character = 0
		default:
			p.Character++
			if r > 0xffff {
				p.Character++
			}
		}
		offset += size
	}
}

func endPosition(text string) position {
	p := position{}
	for len(text) > 0 {
		r, n := utf8.DecodeRuneInString(text)
		text = text[n:]
		switch r {
		case '\r', '\n':
			if r == '\r' {
				text = strings.TrimPrefix(text, "\n")
			}
			p.Line++
			p.Character = 0
		default:
			p.Character++
			if r > 0xffff {
				p.Character++
			}
		}
	}
	return p
}

func (s *session) syncDocument(ctx context.Context, path string, data []byte) (*document, error) {
	uri := fileURI(filepath.Join(s.workspace, path))
	s.mu.Lock()
	d := s.docs[uri]
	if d != nil && d.text == string(data) {
		s.mu.Unlock()
		return d, nil
	}
	if !s.openClose || d != nil && s.syncKind == 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: versioned document synchronization", ErrUnsupported)
	}
	if d == nil && len(s.docs) >= maxDocuments {
		s.mu.Unlock()
		if err := s.closeLeastUsed(ctx); err != nil {
			return nil, err
		}
		s.mu.Lock()
	}
	first, old := d == nil, ""
	var previous document
	if first {
		s.uses++
		d = &document{uri: uri, path: path, changed: make(chan struct{}), opened: s.uses, used: s.uses}
		s.docs[uri] = d
	} else {
		previous = *d
		old = d.text
	}
	d.version++
	d.text, d.hash, d.diag = string(data), digest(data), nil
	version := d.version
	s.mu.Unlock()
	var err error
	if first {
		languageID := s.record.Request.LanguageID
		if id, ok := s.record.Request.LanguageIDs[strings.ToLower(filepath.Ext(path))]; ok {
			languageID = id
		}
		err = s.notify(ctx, "textDocument/didOpen", struct {
			TextDocument struct {
				URI        string `json:"uri"`
				LanguageID string `json:"languageId"`
				Version    int    `json:"version"`
				Text       string `json:"text"`
			} `json:"textDocument"`
		}{TextDocument: struct {
			URI        string `json:"uri"`
			LanguageID string `json:"languageId"`
			Version    int    `json:"version"`
			Text       string `json:"text"`
		}{uri, languageID, version, string(data)}})
	} else {
		type change struct {
			Range *textRange `json:"range,omitempty"`
			Text  string     `json:"text"`
		}
		update := change{Text: string(data)}
		if s.syncKind == 2 {
			update.Range = &textRange{End: endPosition(old)}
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
		}{uri, version}, ContentChanges: []change{update}})
	}
	if err != nil {
		s.mu.Lock()
		if first {
			delete(s.docs, uri)
		} else {
			d.text, d.hash, d.version, d.diag = previous.text, previous.hash, previous.version, previous.diag
		}
		s.mu.Unlock()
		return nil, err
	}
	return d, nil
}
