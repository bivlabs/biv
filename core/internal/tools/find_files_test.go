package tools_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type found struct {
	Paths   []string `json:"paths"`
	Total   int      `json:"total"`
	LeftOut int      `json:"left_out"`
}

func findFiles(t *testing.T, workspace string, args map[string]string) (found, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: workspace, LoopTools: true}).Execute(t.Context(),
		provider.ToolCall{Name: "find_files", Arguments: raw})
	var got found
	if err == nil {
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("find_files %v: %v in %q", args, err, out)
		}
	}
	return got, err
}

func TestFindFilesMatchesNamesAndWordsBestFirst(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{
		".gitignore": "node_modules/\ndist/\n", "README.md": "", "src/login/LoginPage.tsx": "", "src/user_settings.py": "",
		"docs/settings-guide.md": "", "node_modules/login/index.js": "", "dist/login.js": "",
	})
	git(t, workspace, "init", "-q")
	for _, test := range []struct {
		args map[string]string
		want []string
	}{
		{map[string]string{"query": "login"}, []string{"src/login/LoginPage.tsx"}},
		{map[string]string{"query": "User Settings"}, []string{"src/user_settings.py"}},
		{map[string]string{"query": "settings"}, []string{"docs/settings-guide.md", "src/user_settings.py"}},
		{map[string]string{"query": "*.md"}, []string{"README.md", "docs/settings-guide.md"}},
		{map[string]string{"query": "page login"}, []string{"src/login/LoginPage.tsx"}},
		{map[string]string{"query": "settings", "path": "docs"}, []string{"docs/settings-guide.md"}},
		{map[string]string{"query": "index", "path": "node_modules"}, []string{"node_modules/login/index.js"}},
		{map[string]string{"query": "nothing here"}, []string{}},
	} {
		got, err := findFiles(t, workspace, test.args)
		if err != nil || !slices.Equal(got.Paths, test.want) || got.Total != len(test.want) || got.LeftOut != 0 {
			t.Fatalf("find_files %v = %+v, %v; want %q", test.args, got, err, test.want)
		}
	}
}

func TestFindFilesCapsResultsAndCountsTheRest(t *testing.T) {
	files := map[string]string{}
	for i := range 60 {
		files[fmt.Sprintf("notes/item-%02d.txt", i)] = ""
	}
	got, err := findFiles(t, searchWorkspace(t, files), map[string]string{"query": "item"})
	if err != nil || len(got.Paths) != 50 || got.Total != 60 || got.LeftOut != 10 ||
		got.Paths[0] != "notes/item-00.txt" || got.Paths[49] != "notes/item-49.txt" {
		t.Fatalf("got %d paths (%v), total %d, left out %d, %v", len(got.Paths), got.Paths, got.Total, got.LeftOut, err)
	}
}

func TestFindFilesStaysInsideTheWorkspace(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret-plan.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := searchWorkspace(t, map[string]string{"plan.txt": ""})
	if err := os.Symlink(outside, filepath.Join(workspace, "out")); err != nil {
		t.Fatal(err)
	}
	if got, err := findFiles(t, workspace, map[string]string{"query": "plan"}); err != nil || !slices.Equal(got.Paths, []string{"plan.txt"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, path := range []string{"..", "../" + filepath.Base(outside), outside, "out"} {
		if got, err := findFiles(t, workspace, map[string]string{"query": "plan", "path": path}); err == nil {
			t.Fatalf("path %q was searched: %+v", path, got)
		}
	}
	if _, err := findFiles(t, workspace, map[string]string{"query": "plan", "path": "plan.txt"}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("a file as path: %v", err)
	}
}

func TestFindFilesAndSearchContextAreOfferedOnLoopRunsOnly(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{"a.txt": "hit"})
	for _, loop := range []bool{false, true} {
		bound := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: workspace, LoopTools: loop})
		defs := bound.Definitions()
		find := slices.IndexFunc(defs, func(d provider.Tool) bool { return d.Name == "find_files" })
		search := slices.IndexFunc(defs, func(d provider.Tool) bool { return d.Name == "search" })
		if (find >= 0) != loop || search < 0 || strings.Contains(string(defs[search].Parameters), `"context_lines"`) != loop {
			t.Fatalf("loop %t: find_files at %d, search schema %s", loop, find, defs[search].Parameters)
		}
		call := provider.ToolCall{Name: "find_files", Arguments: json.RawMessage(`{"query":"a"}`)}
		if _, err := bound.Execute(t.Context(), call); (err == nil) != loop || !loop && !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("loop %t: find_files returned %v", loop, err)
		}
		call = provider.ToolCall{Name: "search", Arguments: json.RawMessage(`{"path":".","pattern":"hit","context_lines":1}`)}
		if err := bound.Validate(call); (err == nil) != loop {
			t.Fatalf("loop %t: search with context_lines validated as %v", loop, err)
		}
	}
}

func TestFindFilesNeverAsks(t *testing.T) {
	home := searchWorkspace(t, map[string]string{".ssh/id_ed25519": "key"})
	t.Setenv("HOME", home)
	e := tools.Executor{Workspace: home}
	list := e.Assess(t.Context(), provider.ToolCall{Name: "list_files", Arguments: json.RawMessage(`{"path":".ssh"}`)})
	find := e.Assess(t.Context(), provider.ToolCall{Name: "find_files", Arguments: json.RawMessage(`{"query":"id","path":".ssh"}`)})
	if list.Danger() == nil || find.Danger() != nil || len(find.Actions) != 0 {
		t.Fatalf("list_files danger %v; find_files danger %v, actions %v", list.Danger(), find.Danger(), find.Actions)
	}
}
