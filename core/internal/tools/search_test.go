package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func searchWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(workspace))
	for name, content := range files {
		full := filepath.Join(workspace, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return workspace
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v %s", args, err, output)
	}
}

func searchFor(t *testing.T, workspace, path, pattern string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"path": path, "pattern": pattern})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: workspace}).Execute(t.Context(), provider.ToolCall{Name: "search", Arguments: raw})
	if err != nil {
		t.Fatalf("search %q: %v", path, err)
	}
	return result
}

func TestSearchReadsTheFilesGitShowsAndNamedIgnoredFolders(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{
		".gitignore": "node_modules/\ndist/\n", "a/b.txt": "hit", "a-c.txt": "hit",
		"node_modules/pkg/index.js": "hit", "dist/kept.js": "hit", "dist/built.js": "hit",
		"nested/n.txt": "hit", "nested/.gitignore": "out/\n", "nested/out/o.txt": "hit",
	})
	git(t, workspace, "init", "-q")
	git(t, filepath.Join(workspace, "nested"), "init", "-q")
	git(t, workspace, "add", ".gitignore", "a/b.txt")
	git(t, workspace, "add", "-f", "dist/kept.js")
	if err := os.Symlink("a/b.txt", filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ path, want string }{
		{".", "a/b.txt:1:hit\na-c.txt:1:hit\ndist/kept.js:1:hit\nnested/n.txt:1:hit"},
		{"node_modules", "node_modules/pkg/index.js:1:hit"},
		{"node_modules/pkg/index.js", "node_modules/pkg/index.js:1:hit"},
		{"dist", "dist/built.js:1:hit\ndist/kept.js:1:hit"},
		{"nested/out", "nested/out/o.txt:1:hit"},
	} {
		if got := searchFor(t, workspace, test.path, "hit"); got != test.want {
			t.Fatalf("search %q:\n%s\nwant:\n%s", test.path, got, test.want)
		}
	}
}

func TestSearchFindsAuditMarkers(t *testing.T) {
	const marker = "AUDIT_NEEDLE"
	for _, tc := range []struct{ name, data string }{
		{"large.txt", strings.Repeat("x\n", 1<<19) + marker + "\n"},
		{"utf16.txt", "\xff\xfeA\x00U\x00D\x00I\x00T\x00_\x00N\x00E\x00E\x00D\x00L\x00E\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			if err := os.WriteFile(filepath.Join(workspace, tc.name), []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			if got := searchFor(t, workspace, tc.name, marker); !strings.Contains(got, marker) {
				t.Fatalf("marker missing: %q", got)
			}
		})
	}
}

func TestSearchCapHoldsMatchesFromFilesGitShows(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{
		".gitignore": "dist/\n", "dist/bundle.js": strings.Repeat("hit\n", 200), "src/main.go": strings.Repeat("hit\n", 150),
	})
	git(t, workspace, "init", "-q")
	lines := strings.Split(searchFor(t, workspace, ".", "hit"), "\n")
	if len(lines) != 101 || !strings.HasPrefix(lines[100], "[search incomplete; continue search with cursor ") {
		t.Fatalf("got %d lines ending %q", len(lines), lines[len(lines)-1])
	}
	for index, line := range lines[:100] {
		if want := fmt.Sprintf("src/main.go:%d:hit", index+1); line != want {
			t.Fatalf("line %d is %q, want %q", index, line, want)
		}
	}
}

func TestSearchOutsideGitSkipsVendoredFoldersUnlessNamed(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{
		".gitignore": "src/\n", "src/a.go": "hit", "lib/l.go": "hit", "lib/vendor/v.go": "hit",
		"node_modules/p/i.js": "hit", "node_modules/p/node_modules/q/i.js": "hit",
		"vendor/v.go": "hit", "bower_components/b.js": "hit", ".venv/lib/x.py": "hit",
	})
	for _, test := range []struct{ path, want string }{
		{".", "lib/l.go:1:hit\nsrc/a.go:1:hit"},
		{"lib", "lib/l.go:1:hit"},
		{"lib/vendor", "lib/vendor/v.go:1:hit"},
		{"node_modules/p", "node_modules/p/i.js:1:hit\nnode_modules/p/node_modules/q/i.js:1:hit"},
	} {
		if got := searchFor(t, workspace, test.path, "hit"); got != test.want {
			t.Fatalf("search %q:\n%s\nwant:\n%s", test.path, got, test.want)
		}
	}
}
