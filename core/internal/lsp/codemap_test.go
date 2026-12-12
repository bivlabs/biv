package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheCodeMapRunsAServerPerLanguageWhileItIsUsed(t *testing.T) {
	ctx := boundedTestContext(t)
	dir := t.TempDir()
	for _, name := range []string{"main.go", "app.ts", "util.js", "tool.py"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := New(ctx)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	helper := helperArgv("watch", "-")
	row := func(name string, ids map[string]string) Language {
		return Language{Name: name, Server: "fake-" + strings.ToLower(name), Args: helper[1:], LanguageIDs: ids}
	}
	start := time.Unix(1_800_000_000, 0)
	now := start
	c := NewCodeMap(m, CodeMapConfig{Now: func() time.Time { return now }, Idle: 5 * time.Minute, PerWorkspace: 2,
		Languages: []Language{row("Go", map[string]string{".go": "go"}),
			row("TypeScript", map[string]string{".ts": "typescript", ".js": "javascript"}),
			row("Python", map[string]string{".py": "python"}), row("Ruby", map[string]string{".rb": "ruby"})},
		Find: func(name string) (string, error) {
			if name == "fake-ruby" {
				return "", exec.ErrNotFound
			}
			return helper[0], nil
		}})
	query := func(path string) string {
		t.Helper()
		r, err := c.Query(ctx, dir, QueryRequest{Method: "references", Path: path, IncludeDeclaration: true})
		var state struct {
			Languages map[string]string `json:"languages"`
		}
		if err != nil || json.Unmarshal(r.Payload, &state) != nil {
			t.Fatalf("query %s: %s %v", path, r.Payload, err)
		}
		for uri, id := range state.Languages {
			if filepath.Base(uri) == path {
				return id
			}
		}
		return ""
	}
	running := func() string {
		var languages []string
		for _, server := range m.List() {
			if server.State == "running" {
				languages = append(languages, strings.Join(slices.Sorted(maps.Values(server.Request.LanguageIDs)), "+"))
			}
		}
		slices.Sort(languages)
		return fmt.Sprintf("%s (%d records)", strings.Join(languages, " "), len(m.List()))
	}
	if id := query("main.go"); id != "go" || query("main.go") != "go" || running() != "go (1 records)" {
		t.Fatalf("the Go file opened as %q with servers %s", id, running())
	}
	now = start.Add(time.Minute)
	if ts, js := query("app.ts"), query("util.js"); ts != "typescript" || js != "javascript" ||
		running() != "go javascript+typescript (2 records)" {
		t.Fatalf("the TypeScript server opened %q and %q with servers %s", ts, js, running())
	}
	if _, err := c.Query(ctx, dir, QueryRequest{Method: "references", Path: "tool.rb", IncludeDeclaration: true}); !errors.Is(err, ErrUnavailable) ||
		!strings.Contains(err.Error(), "not installed") {
		t.Fatalf("a missing server answered %v", err)
	}
	if _, err := c.Query(ctx, dir, QueryRequest{Method: "references", Path: "notes.txt", IncludeDeclaration: true}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("a file of no known language answered %v", err)
	}
	now = start.Add(2 * time.Minute)
	query("app.ts")
	now = start.Add(3 * time.Minute)
	if id := query("tool.py"); id != "python" || running() != "javascript+typescript python (2 records)" {
		t.Fatalf("a third language did not replace the least recently used server: %q, %s", id, running())
	}
	now = start.Add(7*time.Minute + 30*time.Second)
	c.Reap(ctx)
	if got := running(); got != "python (1 records)" {
		t.Fatalf("after five idle minutes the servers are %s", got)
	}
	if id := query("main.go"); id != "go" || running() != "go python (2 records)" {
		t.Fatalf("a stopped language did not start again: %q, %s", id, running())
	}
}
