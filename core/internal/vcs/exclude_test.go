package vcs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExcludeLocallyKeepsReportsOutOfGit(t *testing.T) {
	copyHome(t)
	f := sandbox(t)
	f.base()
	linked := filepath.Join(t.TempDir(), "linked")
	f.git("worktree", "add", "-q", "--detach", linked)
	f.put("sub/kept.md", "work")
	for _, dir := range []string{filepath.Join(f.root, "sub"), linked, f.root, filepath.Join(f.root, "sub")} {
		if err := ExcludeLocally(dir, ProblemReportPattern); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(f.root, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(string(data), "\n"); len(slices.DeleteFunc(lines, func(l string) bool { return l != ProblemReportPattern })) != 1 {
		t.Fatalf("exclude file:\n%s", data)
	}
	f.put("biv-problem-report-1.md", "words")
	f.put("sub/biv-problem-report-2.md", "words")
	if err := os.WriteFile(filepath.Join(linked, "biv-problem-report-3.md"), []byte("words"), 0644); err != nil {
		t.Fatal(err)
	}
	status := f.git("status", "--porcelain", "--untracked-files=all")
	linkedStatus := f.git("-C", linked, "status", "--porcelain", "--untracked-files=all")
	if !strings.Contains(status, "sub/kept.md") || strings.Contains(status+linkedStatus, "biv-problem-report") {
		t.Fatalf("status:\n%s\nlinked:\n%s", status, linkedStatus)
	}
	if _, err := os.Lstat(filepath.Join(f.root, ".gitignore")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".gitignore written: %v", err)
	}
	outside := t.TempDir()
	if err := ExcludeLocally(outside, ProblemReportPattern); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside a repository: %v %v", entries, err)
	}
}

func TestCopySaveLeavesProblemReportsOut(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	c := f.copyMake(p, "helper-report", "Report", Writes{})
	copyPut(t, c, "same.txt", "work")
	copyPut(t, c, "biv-problem-report-a.md", "words")
	if err := os.MkdirAll(filepath.Join(c.Workspace, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	copyPut(t, c, "sub/biv-problem-report-b.md", "words")
	if k := f.copyEnd(c, "Work"); !slices.Equal(k.Files, []string{"same.txt"}) {
		t.Fatalf("saved %+v", k)
	}
}
