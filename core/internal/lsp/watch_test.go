package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestQueriesTellTheServerAboutFilesChangedOnDisk(t *testing.T) {
	ctx := boundedTestContext(t)
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"main.go", "other.go", "old.go", "kept.go"} {
		write(name, "package main\n")
	}
	m := New(ctx)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := m.Start(ctx, StartRequest{RequestID: "watch", Workspace: dir, Argv: helperArgv("watch", "-"), LanguageID: "go"})
	if err != nil {
		t.Fatalf("start: %+v %v", s, err)
	}
	type state struct {
		Watched []watchedChange   `json:"watched"`
		Docs    map[string]string `json:"docs"`
	}
	query := func(path string) (string, map[string]string) {
		t.Helper()
		r, err := m.Query(ctx, s.ID, QueryRequest{Method: "references", Path: path, IncludeDeclaration: true})
		var got state
		if err != nil || json.Unmarshal(r.Payload, &got) != nil {
			t.Fatalf("query %s: %s %v", path, r.Payload, err)
		}
		var events []string
		for _, change := range got.Watched {
			events = append(events, filepath.Base(change.URI)+":"+strconv.Itoa(change.Type))
		}
		texts := map[string]string{}
		for uri, text := range got.Docs {
			texts[filepath.Base(uri)] = text
		}
		return strings.Join(events, " "), texts
	}
	if events, _ := query("main.go"); events != "" {
		t.Fatalf("an unchanged workspace reported %q", events)
	}
	query("other.go")
	write("main.go", "package main\n\nfunc changed() {}\n")
	write("kept.go", "package main\n\nfunc grown() {}\n")
	write("new.go", "package main\n")
	write("node_modules/dep/index.js", "skipped\n")
	write(".git/HEAD", "skipped\n")
	if err := os.Remove(filepath.Join(dir, "old.go")); err != nil {
		t.Fatal(err)
	}
	events, texts := query("other.go")
	if events != "kept.go:2 new.go:1 old.go:3" || texts["main.go"] != "package main\n\nfunc changed() {}\n" {
		t.Fatalf("changes reached the server as %q with open documents %q", events, texts)
	}
	if err := os.Remove(filepath.Join(dir, "main.go")); err != nil {
		t.Fatal(err)
	}
	events, texts = query("other.go")
	if _, open := texts["main.go"]; events != "main.go:3" || open {
		t.Fatalf("a deleted open document reached the server as %q, still open %v", events, open)
	}
}
