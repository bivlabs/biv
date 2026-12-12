package core_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
)

const renameFixtureFlag = "--rename-fixture-server"

var (
	renameExtensions   = map[string]string{"go": ".go", "python": ".py"}
	renameComments     = map[string]string{"go": "//", "python": "#"}
	renameDeclarations = map[string]*regexp.Regexp{"go": regexp.MustCompile(`^var (\w+) `), "python": regexp.MustCompile(`^def (\w+)\(`)}
	renameIdentifier   = regexp.MustCompile(`^[A-Za-z_]\w*$`)
	renameUsedName     = regexp.MustCompile(`[A-Za-z_]\w*`)
	renameQuoted       = regexp.MustCompile(`"[^"]*"`)
)

func renameServe(t *testing.T) {
	if n := len(os.Args); n >= 3 && os.Args[n-1] == renameFixtureFlag {
		if err := (renameFixture{language: os.Args[n-2], documents: os.Args[n-3]}).serve(); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
}

func renameLanguages(e *core.Engine, test string, installed map[string]bool, documents string) {
	rows := make([]lsp.Language, 0, len(installed))
	for _, language := range slices.Sorted(maps.Keys(installed)) {
		rows = append(rows, lsp.Language{Name: language, Server: "rename-fixture-" + language,
			Args:        []string{"-test.run=^" + test + "$", "--", documents, language, renameFixtureFlag},
			LanguageIDs: map[string]string{renameExtensions[language]: language}})
	}
	e.CodeMap = lsp.NewCodeMap(e.LSP, lsp.CodeMapConfig{Languages: rows, Now: time.Now,
		Find: func(server string) (string, error) {
			if installed[strings.TrimPrefix(server, "rename-fixture-")] {
				return os.Args[0], nil
			}
			return "", os.ErrNotExist
		}})
}

type renameFixture struct{ language, documents string }

type renamePlace struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type renameSpan struct {
	Start renamePlace `json:"start"`
	End   renamePlace `json:"end"`
}

type renameSource struct {
	path  string
	lines []string
}

func (f renameFixture) serve() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		header, err := textproto.NewReader(reader).ReadMIMEHeader()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(header.Get("Content-Length"))
		if err != nil {
			return err
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(reader, body); err != nil {
			return err
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			return err
		}
		if len(msg.ID) == 0 {
			if msg.Method == "exit" {
				return nil
			}
			if err := f.logDocument(msg.Method, msg.Params); err != nil {
				return err
			}
			continue
		}
		result, refusal := f.answer(root, msg.Method, msg.Params)
		reply := map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}
		if refusal != "" {
			reply = map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32803, "message": refusal}}
		}
		data, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
			return err
		}
	}
}

func (f renameFixture) logDocument(method string, params json.RawMessage) error {
	word := map[string]string{"textDocument/didOpen": "open", "textDocument/didClose": "close"}[method]
	if f.documents == "-" || word == "" {
		return nil
	}
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return err
	}
	log, err := os.OpenFile(f.documents, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(log, word, p.TextDocument.URI)
	return errors.Join(err, log.Close())
}

func (f renameFixture) answer(root, method string, params json.RawMessage) (any, string) {
	var p struct {
		Query        string `json:"query"`
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position renamePlace `json:"position"`
		NewName  string      `json:"newName"`
	}
	if len(params) != 0 && json.Unmarshal(params, &p) != nil {
		return nil, "malformed params"
	}
	sources, err := f.sources(root)
	if err != nil {
		return nil, err.Error()
	}
	uri := func(path string) string {
		return (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, path))}).String()
	}
	switch method {
	case "initialize":
		return map[string]any{"capabilities": map[string]any{"textDocumentSync": 1, "workspaceSymbolProvider": true,
			"referencesProvider": true, "renameProvider": true, "diagnosticProvider": map[string]any{}}}, ""
	case "shutdown":
		return nil, ""
	case "textDocument/diagnostic":
		return f.diagnostics(root, sources, p.TextDocument.URI)
	case "workspace/symbol":
		symbols := []any{}
		for _, source := range sources {
			for i, line := range source.lines {
				if m := renameDeclarations[f.language].FindStringSubmatchIndex(line); m != nil && line[m[2]:m[3]] == p.Query {
					symbols = append(symbols, map[string]any{"name": p.Query, "kind": 13, "location": map[string]any{
						"uri": uri(source.path), "range": renameSpan{renamePlace{i, m[2]}, renamePlace{i, m[3]}}}})
				}
			}
		}
		return symbols, ""
	case "textDocument/references", "textDocument/rename":
		uses, ok := f.uses(root, sources, p.TextDocument.URI, p.Position, method == "textDocument/references")
		if !ok {
			return nil, "no name at this position"
		}
		if method == "textDocument/references" {
			locations := []any{}
			for path, spans := range uses {
				for _, span := range spans {
					locations = append(locations, map[string]any{"uri": uri(path), "range": span})
				}
			}
			return locations, ""
		}
		if !renameIdentifier.MatchString(p.NewName) {
			return nil, "not a valid name"
		}
		changes := map[string][]any{}
		for path, spans := range uses {
			for _, span := range spans {
				changes[uri(path)] = append(changes[uri(path)], map[string]any{"range": span, "newText": p.NewName})
			}
		}
		return map[string]any{"changes": changes}, ""
	}
	return nil, "unsupported " + method
}

func (f renameFixture) sources(root string) ([]renameSource, error) {
	var sources []renameSource
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return filepath.SkipDir
		case !d.Type().IsRegular() || filepath.Ext(path) != renameExtensions[f.language]:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		sources = append(sources, renameSource{path: rel, lines: strings.Split(string(data), "\n")})
		return err
	})
	return sources, err
}

func (f renameFixture) uses(root string, sources []renameSource, uri string, at renamePlace, references bool) (map[string][]renameSpan, bool) {
	parsed, err := url.Parse(uri)
	if err != nil {
		return nil, false
	}
	path, err := filepath.Rel(root, filepath.FromSlash(parsed.Path))
	if err != nil {
		return nil, false
	}
	var name string
	for _, source := range sources {
		if source.path == path && at.Line < len(source.lines) {
			name = renameWordAt(source.lines[at.Line], at.Character)
		}
	}
	if name == "" {
		return nil, false
	}
	uses := map[string][]renameSpan{}
	for _, source := range sources {
		if renamePackage(source.path) != renamePackage(path) {
			continue
		}
		for i, line := range source.lines {
			if strings.HasSuffix(line, "// unseen") || references && strings.HasSuffix(line, "// rename only") {
				continue
			}
			for _, start := range f.words(line, name) {
				uses[source.path] = append(uses[source.path], renameSpan{renamePlace{i, start}, renamePlace{i, start + len(name)}})
			}
		}
	}
	return uses, true
}

func (f renameFixture) diagnostics(root string, sources []renameSource, uri string) (any, string) {
	parsed, err := url.Parse(uri)
	if err != nil {
		return nil, err.Error()
	}
	path, err := filepath.Rel(root, filepath.FromSlash(parsed.Path))
	if err != nil {
		return nil, err.Error()
	}
	declared := map[string]bool{"len": true}
	for _, source := range sources {
		for _, line := range source.lines {
			if line == "// no diagnostics" {
				return nil, "diagnostics unavailable"
			}
			if m := renameDeclarations[f.language].FindStringSubmatch(line); m != nil && renamePackage(source.path) == renamePackage(path) {
				declared[m[1]] = true
			}
		}
	}
	items := []any{}
	for _, source := range sources {
		for i, line := range source.lines {
			expr, ok := strings.CutPrefix(line, "var _ = ")
			if source.path != path || !ok {
				continue
			}
			expr, _, _ = strings.Cut(expr, renameComments[f.language])
			var missing []string
			for _, name := range renameUsedName.FindAllString(renameQuoted.ReplaceAllString(expr, ""), -1) {
				if !declared[name] && !slices.Contains(missing, name) {
					missing = append(missing, name)
				}
			}
			if len(missing) != 0 {
				items = append(items, map[string]any{"range": renameSpan{renamePlace{i, 8}, renamePlace{i, len(line)}},
					"severity": 1, "message": "undefined: " + strings.Join(missing, ", "), "source": "fixture"})
			}
		}
	}
	return map[string]any{"kind": "full", "items": items}, ""
}

func (f renameFixture) words(line, name string) []int {
	var starts []int
	quoted := false
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '"':
			quoted = !quoted
		case quoted:
		case strings.HasPrefix(line[i:], renameComments[f.language]):
			return starts
		case strings.HasPrefix(line[i:], name) && (i == 0 || !renameWordByte(line[i-1])) &&
			(i+len(name) == len(line) || !renameWordByte(line[i+len(name)])):
			starts = append(starts, i)
			i += len(name) - 1
		}
	}
	return starts
}

func renameWordAt(line string, at int) string {
	if at < 0 || at >= len(line) || !renameWordByte(line[at]) {
		return ""
	}
	start, end := at, at
	for start > 0 && renameWordByte(line[start-1]) {
		start--
	}
	for end < len(line) && renameWordByte(line[end]) {
		end++
	}
	return line[start:end]
}

func renameWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func renamePackage(path string) string {
	top, _, found := strings.Cut(filepath.ToSlash(path), "/")
	if !found {
		return "."
	}
	return top
}
