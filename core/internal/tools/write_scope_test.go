package tools

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWriteScopeNormalizesAndRefusesPathsOutsideTheWorkspace(t *testing.T) {
	scope, err := NormalizeWriteScope([]string{"./src//core/", "docs", "src/core/a.go", "docs"})
	if err != nil || !slices.Equal(scope, []string{"docs", "src/core"}) {
		t.Fatalf("scope normalized to %q: %v", scope, err)
	}
	for _, bad := range [][]string{nil, {""}, {"  "}, {"/etc"}, {".."}, {"../x"}, {"a/../../x"}, {"a\x00b"}} {
		if _, err := NormalizeWriteScope(bad); !errors.Is(err, ErrArguments) {
			t.Fatalf("scope %q was accepted: %v", bad, err)
		}
	}
	for _, tc := range []struct {
		a, b    []string
		overlap bool
	}{
		{[]string{"a"}, []string{"b"}, false},
		{[]string{"a"}, []string{"ab"}, false},
		{[]string{"a"}, []string{"a/b.go"}, true},
		{[]string{"Src"}, []string{"src/x"}, true},
		{[]string{"."}, []string{"z"}, true},
	} {
		if got := WriteScopesOverlap(tc.a, tc.b); got != tc.overlap || WriteScopesOverlap(tc.b, tc.a) != tc.overlap {
			t.Fatalf("overlap of %q and %q is %v", tc.a, tc.b, got)
		}
	}
}

func TestWriteToolsRefuseWritesOutsideTheirScope(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	for _, dir := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(workspace, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workspace, "b", "kept.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(workspace, "b"), filepath.Join(workspace, "a", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "a", "away")); err != nil {
		t.Fatal(err)
	}
	executor := Executor{Workspace: workspace, Policy: Policy{Write: true, WriteScope: []string{"a"}}}
	write := func(path string) error {
		_, err := BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "write_file",
			Arguments: []byte(`{"path":"` + path + `","content":"new"}`)})
		return err
	}
	if err := write("a/in.txt"); err != nil {
		t.Fatalf("a write inside the scope was refused: %v", err)
	}
	for _, path := range []string{"b/kept.txt", "top.txt", "a/../b/kept.txt", "a/link/kept.txt", "a/away/x.txt"} {
		if err := write(path); !errors.Is(err, ErrPermission) {
			t.Fatalf("a write to %s outside the scope was not refused: %v", path, err)
		}
	}
	if _, err := BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "edit_file",
		Arguments: []byte(`{"path":"b/kept.txt","old":"old","new":"new"}`)}); !errors.Is(err, ErrPermission) {
		t.Fatalf("an edit outside the scope was not refused: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "b", "kept.txt")); err != nil || string(data) != "old" {
		t.Fatalf("a refused write changed the file: %q %v", data, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("a write escaped through a link: %v %v", entries, err)
	}
	unscoped := Executor{Workspace: workspace, Policy: Policy{Write: true}}
	if _, err := BoundWorkspaceForTest(t, unscoped).Execute(t.Context(), provider.ToolCall{Name: "write_file",
		Arguments: []byte(`{"path":"b/free.txt","content":"x"}`)}); err != nil {
		t.Fatalf("a write without a scope was refused: %v", err)
	}
}
