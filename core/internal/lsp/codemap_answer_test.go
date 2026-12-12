package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func (h *helper) symbols(msg envelope) {
	var params struct {
		Query string `json:"query"`
	}
	h.must(json.Unmarshal(msg.Params, &params))
	h.require(h.mode == "names" && slices.Contains([]string{"Value", "Many", "Missing", "Lost"}, params.Query), "workspace symbol query")
	var dir string
	for uri := range h.docs {
		dir = uri[:strings.LastIndex(uri, "/")+1]
	}
	switch params.Query {
	case "Many":
		many := make([]string, 10)
		for i := range many {
			many[i] = `{"name":"Many","kind":12,"location":` + helperLocation(dir+"main.go", 2, 5) + `}`
		}
		h.respond(msg.ID, "["+strings.Join(many, ",")+"]")
		return
	case "Missing":
		h.respond(msg.ID, "[]")
		return
	case "Lost":
		h.respond(msg.ID, `[{"name":"Lost","kind":12,"location":`+helperLocation(dir+"lost.go", 0, 0)+`}]`)
		return
	}
	h.respond(msg.ID, `[`+
		`{"name":"Value","kind":12,"location":`+helperLocation(dir+"main.go", 2, 5)+`},`+
		`{"name":"Engine.Value","kind":6,"containerName":"pkg","location":`+helperLocation(dir+"other.go", 1, 0)+`},`+
		`{"name":"ValueOf","kind":12,"location":`+helperLocation(dir+"main.go", 3, 5)+`},`+
		`{"name":"Value","kind":13,"location":`+helperLocation("file:///outside/value.go", 9, 0)+`}]`)
}

func helperLocation(uri string, line, character int) string {
	return fmt.Sprintf(`{"uri":%q,"range":{"start":{"line":%d,"character":%d},"end":{"line":%d,"character":%d}}}`,
		uri, line, character, line, character+1)
}

func (h *helper) locations(msg envelope, uri string) {
	dir := uri[:strings.LastIndex(uri, "/")+1]
	if msg.Method == "textDocument/definition" {
		h.respond(msg.ID, fmt.Sprintf(`[{"targetUri":%q,"targetRange":{"start":{"line":2,"character":0},"end":{"line":2,"character":29}},`+
			`"targetSelectionRange":{"start":{"line":2,"character":5},"end":{"line":2,"character":10}}}]`, dir+"main.go"))
		return
	}
	var params struct {
		Position position `json:"position"`
		Context  struct {
			IncludeDeclaration bool `json:"includeDeclaration"`
		} `json:"context"`
	}
	h.must(json.Unmarshal(msg.Params, &params))
	h.require(!strings.HasSuffix(uri, "/other.go") || params.Position == (position{1, 14}) && params.Context.IncludeDeclaration,
		"other.go references asked at the name Value with the declaration")
	var locations []string
	for i := range 150 {
		switch {
		case strings.HasSuffix(uri, "/long.go"):
			if i < 30 {
				locations = append(locations, helperLocation(dir+"long.go", 0, i))
			}
		case i%2 == 0:
			locations = append(locations, helperLocation(dir+"main.go", 2, i))
		default:
			locations = append(locations, helperLocation(dir+"other.go", 1, i))
		}
	}
	slices.Reverse(locations)
	h.respond(msg.ID, "["+strings.Join(locations, ",")+"]")
}

func (h *helper) pushNames(doc helperDoc) {
	diagnostics := "[]"
	if strings.Contains(doc.Text, "broken") {
		diagnostics = `[{"range":{"start":{"line":1,"character":4},"end":{"line":1,"character":5}},"severity":1,"message":"undefined:\n x","source":"compiler"},` +
			`{"range":{"start":{"line":2,"character":0},"end":{"line":2,"character":1}},"severity":2,"message":"unused"},` +
			`{"range":{"start":{"line":2,"character":0},"end":{"line":2,"character":1}},"severity":3,"message":"a note"},` +
			`{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"message":"plain"}]`
	}
	version := fmt.Sprintf(`,"version":%d`, doc.Version)
	if strings.Contains(doc.Text, "unversioned") {
		version = ""
	}
	h.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":%q%s,"diagnostics":%s}}`,
		doc.URI, version, diagnostics))
}

func namesCodeMap(t *testing.T) (*CodeMap, string) {
	t.Helper()
	ctx := boundedTestContext(t)
	dir := t.TempDir()
	for name, text := range map[string]string{
		"main.go":   "package main\n// filler\nfunc Value() int { return 1 }\nfunc ValueOf() int { return Value() }\n",
		"other.go":  "package main\nfunc (Engine) Value() int { return 2 }\n",
		"clean.go":  "package main\n",
		"loose.go":  "package main // unversioned\n",
		"broken.go": "package main\nvar broken = x\n\n",
		"long.go":   strings.Repeat("a", 5000) + "\n",
		"notes.txt": "text\n",
		"tool.rb":   "puts 1\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := New(ctx)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	helper := helperArgv("names", "-")
	return NewCodeMap(m, CodeMapConfig{Now: time.Now, Idle: time.Hour, PerWorkspace: 2,
		Languages: []Language{{Name: "Go", Server: "fake-go", Args: helper[1:], LanguageIDs: map[string]string{".go": "go"}},
			{Name: "Ruby", Server: "fake-ruby", LanguageIDs: map[string]string{".rb": "ruby"}}},
		Find: func(name string) (string, error) {
			if name == "fake-ruby" {
				return "", exec.ErrNotFound
			}
			return helper[0], nil
		}}), dir
}

func TestTheCodeMapAnswersNamesInShortLines(t *testing.T) {
	c, dir := namesCodeMap(t)
	ctx := boundedTestContext(t)
	answer := func(request QueryRequest) Answer {
		t.Helper()
		a, err := c.Answer(ctx, dir, request)
		if err != nil {
			t.Fatalf("%s: %+v %v", request.Method, a, err)
		}
		return a
	}
	expect := func(a Answer, total int, lines ...string) {
		t.Helper()
		if a.Total != total || !slices.Equal(a.Lines, lines) {
			t.Fatalf("%s answered %d %q, want %d %q", a.Method, a.Total, a.Lines, total, lines)
		}
	}
	expect(answer(QueryRequest{Method: "symbols", Path: "main.go", Name: "Value"}), 4,
		"main.go:3:6: function Value", "other.go:2:1: method Engine.Value in pkg",
		"main.go:4:6: function ValueOf", "/outside/value.go:10:1: variable Value")
	expect(answer(QueryRequest{Method: "definition", Path: "main.go", Name: "Value"}), 3,
		"main.go:3:6: func Value() int { return 1 }", "other.go:2:1: func (Engine) Value() int { return 2 }",
		"/outside/value.go:10:1")
	expect(answer(QueryRequest{Method: "definition", Path: "main.go", Line: 3, Character: 30}), 1,
		"main.go:3:6: func Value() int { return 1 }")
	references := answer(QueryRequest{Method: "references", Path: "main.go", Line: 2, Character: 5, IncludeDeclaration: true})
	if references.Total != 150 || len(references.Lines) != 101 ||
		references.Lines[0] != "main.go:3:1: func Value() int { return 1 }" ||
		references.Lines[74] != "main.go:3:149: func Value() int { return 1 }" ||
		references.Lines[99] != "other.go:2:50: func (Engine) Value() int { return 2 }" ||
		references.Lines[100] != "[references truncated at 100 of 150]" {
		t.Fatalf("references were not sorted and cut at 100 of 150: %d %q", references.Total, references.Lines)
	}
	byName := answer(QueryRequest{Method: "references", Path: "main.go", Name: "Value", IncludeDeclaration: true})
	if byName.Total != 150 || !slices.Equal(byName.Lines, references.Lines) || len(byName.Problems) != 0 {
		t.Fatalf("references by name were not those of each declaration once: %d %v", byName.Total, byName.Problems)
	}
	many := answer(QueryRequest{Method: "references", Path: "main.go", Name: "Many"})
	if many.Total != 150 || !slices.Equal(many.Problems, []string{"[declarations truncated at 8 of 10]"}) {
		t.Fatalf("references of ten declarations: %d %q", many.Total, many.Problems)
	}
	expect(answer(QueryRequest{Method: "references", Path: "main.go", Name: "Missing"}), 0)
	if missing := answer(QueryRequest{Method: "references", Path: "main.go", Name: "Missing"}); !slices.Equal(missing.Problems,
		[]string{"no declaration in the workspace is named Missing"}) {
		t.Fatalf("a name with no declaration: %q", missing.Problems)
	}
	expect(answer(QueryRequest{Method: "diagnostics", Path: "broken.go"}), 3,
		"broken.go:2:5: error: undefined: x (compiler)", "broken.go:3:1: warning: unused", "broken.go:1:1: error: plain")
	expect(answer(QueryRequest{Method: "diagnostics", Path: "clean.go"}), 0)
	if err := os.WriteFile(filepath.Join(dir, "clean.go"), []byte("package main\nvar broken = x\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := answer(QueryRequest{Method: "diagnostics", Path: "clean.go"})
	expect(changed, 3, "clean.go:2:5: error: undefined: x (compiler)", "clean.go:3:1: warning: unused", "clean.go:1:1: error: plain")
	if !slices.Equal(changed.Files, []string{"clean.go"}) || len(changed.Problems) != 0 {
		t.Fatalf("the changed file's diagnostics were not the current version's: %+v", changed)
	}
}

func TestTheCodeMapBoundsItsAnswers(t *testing.T) {
	c, dir := namesCodeMap(t)
	ctx := boundedTestContext(t)
	long, err := c.Answer(ctx, dir, QueryRequest{Method: "references", Path: "long.go"})
	cut := "long.go:1:1: " + strings.Repeat("a", maxAnswerLine) + " [line truncated]"
	if err != nil || long.Total != 30 || len(long.Lines) != 8 || long.Lines[0] != cut ||
		long.Lines[7] != "[references truncated at 7 of 30]" {
		t.Fatalf("long lines were not cut at 4 KiB and 32 KiB: %d %d %v", long.Total, len(long.Lines), err)
	}
	several, err := c.Diagnose(ctx, dir, []string{"broken.go", "notes.txt", "tool.rb", "clean.go"})
	if err != nil || several.Total != 3 || !slices.Equal(several.Files, []string{"broken.go", "tool.rb", "clean.go"}) ||
		len(several.Problems) != 1 || !strings.HasPrefix(several.Problems[0], "tool.rb: ") ||
		!strings.Contains(several.Problems[0], "(fake-ruby) is not installed") {
		t.Fatalf("diagnostics of several files: %+v %v", several, err)
	}
	if none, err := c.Diagnose(ctx, dir, []string{"notes.txt", "README.md"}); err != nil || none.Total != 0 ||
		!slices.Equal(none.Problems, []string{"none of the 2 files has a known language"}) {
		t.Fatalf("files of no known language: %+v %v", none, err)
	}
	loose, err := c.Diagnose(ctx, dir, []string{"loose.go", "clean.go"})
	if err != nil || len(loose.Problems) != 1 || !strings.HasPrefix(loose.Problems[0], "loose.go: the server's report is unversioned") {
		t.Fatalf("an unversioned report was not flagged: %+v %v", loose, err)
	}
	var many []string
	for i := range maxDiagnosed + 1 {
		many = append(many, fmt.Sprintf("missing%d.go", i))
	}
	capped, err := c.Diagnose(ctx, dir, many)
	if err == nil || len(capped.Files) != maxDiagnosed || capped.Problems[0] != "[files truncated at 32 of 33]" ||
		len(capped.Problems) != maxDiagnosed+1 {
		t.Fatalf("diagnostics did not stop at 32 files or did not fail when every file failed: %d %q %v",
			len(capped.Files), capped.Problems, err)
	}
	if _, err := c.Diagnose(ctx, dir, []string{"tool.rb"}); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("a language without a server answered %v", err)
	}
	if _, err := c.Answer(ctx, dir, QueryRequest{Method: "definition", Name: "Value"}); !errors.Is(err, ErrInvalid) ||
		!strings.Contains(err.Error(), "any file of the language") {
		t.Fatalf("a definition by name without a file of its language answered %v", err)
	}
	if _, err := c.Answer(ctx, dir, QueryRequest{Method: "references", Path: "main.go", Name: "Lost"}); err == nil ||
		!strings.Contains(err.Error(), "lost.go") {
		t.Fatalf("references whose every declaration failed answered %v", err)
	}
	if _, err := c.Query(ctx, dir, QueryRequest{Method: "references", Path: "main.go", Name: "Value"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a server was asked references with a name: %v", err)
	}
	for _, request := range []QueryRequest{
		{Method: "definition", Path: "main.go", Name: "Value", Line: 2},
		{Method: "references", Path: "main.go", Name: "Value", Character: 3},
		{Method: "symbols", Path: "main.go"},
	} {
		if _, err := c.Answer(ctx, dir, request); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v was not refused: %v", request, err)
		}
	}
	if _, err := c.Answer(ctx, dir, QueryRequest{Method: "callers", Path: "main.go"}); !errors.Is(err, ErrUnsupported) ||
		!strings.Contains(err.Error(), "server's own result") {
		t.Fatalf("callers was shortened: %v", err)
	}
}

func TestSymbolsNeedTheServersWorkspaceSymbolProvider(t *testing.T) {
	ctx := boundedTestContext(t)
	dir := t.TempDir()
	writeTestDocument(t, dir, "package main\n")
	m := New(ctx)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := m.Start(ctx, StartRequest{RequestID: "no-symbols", Workspace: dir, Argv: helperArgv("watch", "-"), LanguageID: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Query(ctx, s.ID, QueryRequest{Method: "symbols", Path: "main.go", Name: "Value"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("an unadvertised workspace symbol query was sent: %v", err)
	}
}
