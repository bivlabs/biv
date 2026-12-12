package tools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSelectedTextChangesRequireWriteAndEveryCurrentBase(t *testing.T) {
	workspace := t.TempDir()
	for _, name := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte("before\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	changes := []TextChange{
		{Path: "a.go", BeforeSHA256: textHash("before\n"), AfterSHA256: textHash("first\n"), Text: "first\n"},
		{Path: "b.go", BeforeSHA256: textHash("before\n"), AfterSHA256: textHash("second\n"), Text: "second\n"},
	}
	executor := Executor{Workspace: workspace}
	if _, err := executor.ApplyTextChanges(t.Context(), "", changes); !errors.Is(err, ErrPermission) {
		t.Fatalf("edit bypassed write permission: %v", err)
	}
	executor.Policy.Write = true
	if err := os.WriteFile(filepath.Join(workspace, "b.go"), []byte("other work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if results, err := executor.ApplyTextChanges(t.Context(), "", changes); err == nil || len(results) != 0 {
		t.Fatalf("stale base began editing: %+v %v", results, err)
	}
	data, err := os.ReadFile(filepath.Join(workspace, "a.go"))
	if err != nil || string(data) != "before\n" {
		t.Fatal("first file changed before all bases were checked")
	}
	if err := os.WriteFile(filepath.Join(workspace, "b.go"), []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	results, err := executor.ApplyTextChanges(t.Context(), "", changes)
	if err != nil || len(results) != 2 || results[0].State != "applied" || results[1].State != "applied" {
		t.Fatalf("selected text apply: %+v, %v", results, err)
	}
	for i, change := range changes {
		data, err := os.ReadFile(filepath.Join(workspace, change.Path))
		info, statErr := os.Stat(filepath.Join(workspace, change.Path))
		if err != nil || string(data) != change.Text || statErr != nil || info.Mode().Perm() != 0600 ||
			results[i].SHA256 != change.AfterSHA256 {
			t.Fatalf("wrong final bytes or mode: %q %v %v", data, err, statErr)
		}
	}
	if _, err := executor.ApplyTextChanges(t.Context(), "", changes); err == nil {
		t.Fatal("a second application ignored its now-stale base")
	}
}

func TestSelectedTextChangesRefuseSymlinksAndInvalidAfterHashes(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "target"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "target"), filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	executor := Executor{Workspace: workspace, Policy: Policy{Write: true}}
	input := []TextChange{{Path: "link", BeforeSHA256: textHash("outside"), AfterSHA256: textHash("new"), Text: "new"}}
	if _, err := executor.ApplyTextChanges(t.Context(), "", input); err == nil {
		t.Fatal("selected edit followed a symlink")
	}
	input[0].Path, input[0].AfterSHA256 = "file", textHash("different")
	if _, err := executor.ApplyTextChanges(t.Context(), "", input); !errors.Is(err, ErrArguments) {
		t.Fatalf("changed replacement hash accepted: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(outside, "target"))
	if err != nil || string(data) != "outside" {
		t.Fatal("outside file changed")
	}
}
