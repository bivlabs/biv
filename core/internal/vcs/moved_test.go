package vcs

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func movedCountRuns(t *testing.T, f *fixture) func() int {
	t.Helper()
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	script := filepath.Join(dir, "git")
	body := fmt.Sprintf("#!/bin/sh\necho run >> %q\nexec %q \"$@\"\n", count, f.g.bin)
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	f.d.lookup = func(name string) (string, error) {
		if name == "git" {
			return script, nil
		}
		return exec.LookPath(name)
	}
	return func() int {
		data, err := os.ReadFile(count)
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "run\n")
	}
}

func movedRecords(n int, prefix string) []Recorded {
	var list []Recorded
	for i := range n {
		list = append(list, Recorded{Folder: fmt.Sprintf("/gone/copy-%d", i), Prefix: prefix, Commit: fmt.Sprintf("%040x", i+1)})
	}
	return list
}

func TestMovedFindsOnlyTheFolderTheProjectLeft(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f := sandbox(t)
	f.base()
	f.put("site/index", "home")
	f.git("add", "site/index")
	f.git("commit", "-qm", "second")
	commit, old := f.git("rev-parse", "HEAD"), f.root
	moved := filepath.Join(projectFolder(t), "app")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	runs := movedCountRuns(t, f)
	ctx := t.Context()
	rec := Recorded{Folder: old, Prefix: "", Commit: commit}

	before := runs()
	if got := f.d.Moved(ctx, moved, []Recorded{rec}); !slices.Equal(got, []string{old}) {
		t.Fatalf("moved folder = %v, want %s", got, old)
	}
	if n := runs() - before; n != 4 {
		t.Fatalf("first answer ran Git %d times, want 4: two to name the project, one for every commit, one for ancestry", n)
	}
	before = runs()
	if got := f.d.Moved(ctx, moved, append(movedRecords(30, ""), rec)); !slices.Equal(got, []string{old}) {
		t.Fatalf("among unknown commits = %v", got)
	}
	if n := runs() - before; n != 2 {
		t.Fatalf("31 candidates ran Git %d times, want 2: one for every commit, one for the commit found", n)
	}
	before = runs()
	if got := f.d.Moved(ctx, moved, movedRecords(30, "elsewhere/")); got != nil || runs() != before {
		t.Fatalf("other places = %v after %d Git runs, want none and none", got, runs()-before)
	}
	if got := f.d.Moved(ctx, moved, []Recorded{{Folder: old, Commit: "-" + commit[1:]}}); got != nil || runs() != before {
		t.Fatalf("an option-shaped commit = %v after %d Git runs", got, runs()-before)
	}

	site := filepath.Join(moved, "site")
	if got := f.d.Moved(ctx, site, []Recorded{rec}); got != nil {
		t.Fatalf("another place in the repository = %v", got)
	}
	if got := f.d.Moved(ctx, site, []Recorded{{Folder: filepath.Join(old, "site"), Prefix: "site/", Commit: commit}}); !slices.Equal(got, []string{filepath.Join(old, "site")}) {
		t.Fatalf("the same place = %v", got)
	}

	lookalike := filepath.Join(projectFolder(t), "app")
	projectGitIn(f, filepath.Dir(lookalike), "init", "-q", "--template=", "-b", "main", lookalike)
	if err := os.WriteFile(filepath.Join(lookalike, "page"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	projectGitIn(f, lookalike, "add", "page")
	projectGitIn(f, lookalike, "commit", "-qm", "base")
	if got := f.d.Moved(ctx, lookalike, []Recorded{rec}); got != nil {
		t.Fatalf("a look-alike project named the moved folder: %v", got)
	}
	if got := f.d.Moved(ctx, moved, []Recorded{{Folder: lookalike, Prefix: "", Commit: commit}}); !slices.Equal(got, []string{lookalike}) {
		t.Fatalf("an old path reused by another project = %v", got)
	}
	clone := filepath.Join(projectFolder(t), "app")
	projectGitIn(f, moved, "clone", "-q", moved, clone)
	if got := f.d.Moved(ctx, moved, []Recorded{{Folder: clone, Prefix: "", Commit: commit}}); got != nil {
		t.Fatalf("a copy that still holds the commit = %v", got)
	}
	if got := f.d.Moved(ctx, projectFolder(t), []Recorded{rec}); got != nil {
		t.Fatalf("a folder without Git = %v", got)
	}
}
