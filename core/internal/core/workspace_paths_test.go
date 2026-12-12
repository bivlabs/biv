package core_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkspacePathsRankByNameAndHonourGitIgnore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	engine := goalFixtureEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{}, nil }})
	for _, git := range []bool{true, false} {
		workspace, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for name, content := range map[string]string{"internal/tui/render.go": "", "internal/tui/render_test.go": "",
			"README.md": "", ".gitignore": "build/\n", "build/out.bin": "", ".github/workflows/ci.yml": ""} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(workspace, name)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workspace, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if git {
			if output, err := exec.Command("git", "-C", workspace, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v %s", err, output)
			}
		}
		list := func(query core.WorkspacePathQuery) []string {
			t.Helper()
			paths, err := engine.WorkspacePaths(t.Context(), workspace, query)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range paths {
				name := entry.Path
				if entry.Dir {
					name += "/"
				}
				names = append(names, name)
			}
			return names
		}
		expect := func(query core.WorkspacePathQuery, want ...string) {
			t.Helper()
			if got := list(query); !slices.Equal(got, want) {
				t.Fatalf("git=%v %+v: got %q, want %q", git, query, got, want)
			}
		}
		expect(core.WorkspacePathQuery{Query: "render", Limit: 2}, "internal/tui/render.go", "internal/tui/render_test.go")
		expect(core.WorkspacePathQuery{Query: "TUI", Limit: 1}, "internal/tui/")
		root := []string{".git/", ".github/", "build/", "internal/", ".gitignore", "README.md"}
		if git {
			expect(core.WorkspacePathQuery{Query: "out", Limit: 20})
			expect(core.WorkspacePathQuery{Limit: 4}, ".github/", "internal/", "README.md", ".gitignore")
		} else {
			root = root[1:]
			expect(core.WorkspacePathQuery{Query: "out", Limit: 20}, "build/out.bin")
			expect(core.WorkspacePathQuery{Limit: 5}, "build/", ".github/", "internal/", "README.md", ".gitignore")
		}
		expect(core.WorkspacePathQuery{Folder: true, Dir: "internal/tui", Prefix: "REN", Limit: 10},
			"internal/tui/render.go", "internal/tui/render_test.go")
		expect(core.WorkspacePathQuery{Folder: true, Limit: 10}, root...)
		if err := os.Symlink(t.TempDir(), filepath.Join(workspace, "outside")); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{"../x", "outside"} {
			if _, err := engine.WorkspacePaths(t.Context(), workspace, core.WorkspacePathQuery{Folder: true, Dir: dir, Limit: 10}); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("git=%v: folder %q outside the workspace returned %v", git, dir, err)
			}
		}
	}
}
