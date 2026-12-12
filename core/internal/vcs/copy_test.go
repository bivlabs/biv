package vcs

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func copyHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func (f *fixture) copyPerson() string {
	f.t.Helper()
	index, err := os.ReadFile(filepath.Join(f.root, ".git", "index"))
	if err != nil {
		f.t.Fatal(err)
	}
	var refs []string
	for _, line := range strings.Split(f.git("for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		if !strings.HasPrefix(line, "refs/heads/"+keepPrefix) {
			refs = append(refs, line)
		}
	}
	return strings.Join([]string{f.git("rev-parse", "HEAD"), f.git("branch", "--show-current"), fmt.Sprintf("%x", sha256.Sum256(index)),
		strings.Join(refs, "\n"), f.git("status", "--porcelain", "--untracked-files=all"), f.git("worktree", "list", "--porcelain")}, "\n--\n")
}

func (f *fixture) copyMake(p Point, id, name string, w Writes) WorkCopy {
	f.t.Helper()
	c, err := f.d.Copy(f.t.Context(), p, id, name, ".", w)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) copyEnd(c WorkCopy, goal string) Kept {
	f.t.Helper()
	k, err := f.d.EndCopy(f.t.Context(), c, goal)
	if err != nil {
		f.t.Fatal(err)
	}
	return k
}

func copyPut(t *testing.T, c WorkCopy, path, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.Workspace, path), []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func copyRepository(t *testing.T) (*fixture, Point) {
	t.Helper()
	f := sandbox(t)
	f.base()
	f.put(".gitignore", ".env\nnode_modules/\n")
	f.git("add", ".gitignore")
	f.git("commit", "-qm", "ignore")
	f.put(".env", "secret")
	f.put("node_modules/pkg/index.js", "installed")
	return f, f.start("lead")
}

func TestCopiesWriteTheSameFileAtOnce(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	f.put("page", "lead edit")
	w := Writes{Files: map[string]Write{"page": {Before: imageOf("old"), After: imageOf("lead edit")}}}
	before := f.copyPerson()
	copies := make([]WorkCopy, 2)
	var made sync.WaitGroup
	for i, name := range []string{"Left", "Right"} {
		made.Go(func() { copies[i] = f.copyMake(p, "helper-"+strings.ToLower(name), name, w) })
	}
	made.Wait()
	left, right := copies[0], copies[1]
	if left.Branch != "biv/left" || right.Branch != "biv/right" || left.Base != right.Base || left.Base == p.Head ||
		!strings.HasPrefix(left.Dir, filepath.Join(f.root, ".git", copiesDir)+string(filepath.Separator)) {
		t.Fatalf("copies %+v %+v", left, right)
	}
	for _, c := range copies {
		if b, err := os.ReadFile(filepath.Join(c.Workspace, "page")); err != nil || string(b) != "lead edit" {
			t.Fatalf("the copy does not hold the lead's write: %q %v", b, err)
		}
		for _, ignored := range []string{".env", "node_modules"} {
			if _, err := os.Lstat(filepath.Join(c.Workspace, ignored)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("ignored %s is in a fresh copy: %v", ignored, err)
			}
		}
	}
	start := make(chan struct{})
	var wrote sync.WaitGroup
	for _, c := range copies {
		wrote.Go(func() {
			<-start
			copyPut(t, c, "same.txt", "from "+c.Branch)
		})
	}
	close(start)
	wrote.Wait()
	kl, kr := f.copyEnd(left, "Left work"), f.copyEnd(right, "Right work")
	for _, k := range []Kept{kl, kr} {
		if !slices.Equal(k.Files, []string{"same.txt"}) || f.git("show", k.Branch+":same.txt") != "from "+k.Branch ||
			f.git("show", k.Branch+":page") != "lead edit" || f.git("rev-parse", k.Branch+"^") != left.Base {
			t.Fatalf("branch %+v does not hold exactly its own copy's work", k)
		}
	}
	if again := f.copyEnd(left, "Left work"); again.Branch != kl.Branch || !slices.Equal(again.Files, kl.Files) {
		t.Fatalf("ending again %+v, first %+v", again, kl)
	}
	if after := f.copyPerson(); after != before {
		t.Fatalf("the person's repository changed:\n%s\n----\n%s", before, after)
	}
	if f.read("page") != "lead edit" || f.read(".env") != "secret" {
		t.Fatal("the person's files changed")
	}
	if _, err := os.Lstat(filepath.Join(f.root, "same.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a copy's file reached the folder: %v", err)
	}
	if list, err := os.ReadDir(filepath.Join(f.root, ".git", copiesDir)); err != nil || len(list) != 0 {
		t.Fatalf("copies left behind: %v %v", list, err)
	}
}

func TestCopiesOfOneStateShareOneBase(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	f.put("page", "lead edit")
	w := Writes{Files: map[string]Write{"page": {Before: imageOf("old"), After: imageOf("lead edit")}}}
	var bases []string
	for i, at := range []string{"978307200 +0000", "978307207 +0000"} {
		f.d.testEnv = []string{"GIT_AUTHOR_DATE=" + at, "GIT_COMMITTER_DATE=" + at}
		c := f.copyMake(p, fmt.Sprintf("clock-%d", i), "Clock", w)
		bases = append(bases, c.Base)
		f.copyEnd(c, "Clock")
	}
	f.d.testEnv = nil
	if bases[0] != bases[1] || bases[0] == p.Head || f.git("show", "-s", "--format=%ct", bases[0]) != f.git("show", "-s", "--format=%ct", p.Head) {
		t.Fatalf("copies of one state got bases %v from %s", bases, p.Head)
	}
}

func TestCopyNothingChangedDropsTheReservation(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	c := f.copyMake(p, "idle", "Idle", Writes{})
	if k := f.copyEnd(c, "Nothing"); k.Branch != "" || len(k.Files) != 0 || f.git("for-each-ref", "refs/heads/biv/") != "" {
		t.Fatalf("kept %+v", k)
	}
}

func TestCopyRefusals(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	before := f.copyPerson()
	for _, id := range []string{"", "../out", "a/b"} {
		if _, err := f.d.Copy(t.Context(), p, id, "x", ".", Writes{}); !errors.Is(err, ErrCopy) {
			t.Fatalf("%q: %v", id, err)
		}
	}
	if _, err := f.d.EndCopy(t.Context(), WorkCopy{ID: "x", Root: f.root, Dir: f.root, Base: p.Head, Branch: "topic"}, "x"); !errors.Is(err, ErrCopy) {
		t.Fatal(err)
	}
	if after := f.copyPerson(); after != before {
		t.Fatal("a refused copy changed the repository")
	}
}

func TestStartEndsCopiesAStoppedEngineLeft(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	saved := f.copyMake(p, "saved", "Saved", Writes{})
	copyPut(t, saved, "draft.txt", "unsaved work")
	lost := f.copyMake(p, "lost", "Lost", Writes{})
	if err := os.RemoveAll(lost.Dir); err != nil {
		t.Fatal(err)
	}
	theirs := filepath.Join(t.TempDir(), "theirs")
	f.git("worktree", "add", "--detach", theirs, "HEAD")
	if err := os.RemoveAll(theirs); err != nil {
		t.Fatal(err)
	}
	f.d = New().(*systemGit)
	f.start("next")
	if f.git("show", "biv/saved:draft.txt") != "unsaved work" || f.git("for-each-ref", "refs/heads/biv/lost") != "" {
		t.Fatal("a stopped engine's copy was not saved to its branch, or an empty one kept its reservation")
	}
	if list, err := os.ReadDir(filepath.Join(f.root, ".git", copiesDir)); err != nil || len(list) != 0 {
		t.Fatalf("copies left behind: %v %v", list, err)
	}
	entries, err := os.ReadDir(filepath.Join(f.root, ".git", "worktrees"))
	if err != nil || len(entries) != 1 || !strings.Contains(f.git("worktree", "list", "--porcelain"), theirs) {
		t.Fatalf("the person's own worktree entry was touched, or Biv's stayed: %v %v", entries, err)
	}
}
