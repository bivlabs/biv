package vcs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func (f *fixture) combineKept(p Point, id, path, text string) Kept {
	f.t.Helper()
	c := f.copyMake(p, id, id, Writes{})
	copyPut(f.t, c, path, text)
	return f.copyEnd(c, id)
}

func TestCombineOnlyWhatAppliesAndKeepTheBranches(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	left, right, other := f.combineKept(p, "left", "same.txt", "from left"), f.combineKept(p, "right", "same.txt", "from right"),
		f.combineKept(p, "other", "other.txt", "other work")
	tips := f.git("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/biv/")
	head := f.git("rev-parse", "HEAD")
	out, err := f.d.Combine(t.Context(), p, []string{left.Branch, right.Branch, other.Branch})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Combined, []string{"biv/left", "biv/other"}) || out.Reason != Overlap || len(out.Conflicted) != 1 ||
		out.Conflicted[0].Branch != "biv/right" || !slices.Equal(out.Conflicted[0].Files, []string{"same.txt"}) ||
		!slices.Equal(out.Files, []string{"other.txt", "same.txt"}) {
		t.Fatalf("combined %+v", out)
	}
	if f.git("rev-parse", "HEAD") != out.Commit || f.git("rev-parse", "HEAD^") != head || f.git("rev-list", "--count", "--merges", head+"..HEAD") != "0" ||
		f.git("branch", "--show-current") != "topic" || f.read("same.txt") != "from left" || f.read("other.txt") != "other work" {
		t.Fatal("the combined work is not one ordinary commit on the current branch")
	}
	if f.git("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/biv/") != tips {
		t.Fatal("combining moved or deleted a kept branch")
	}
	c := f.end(p, "Combine", Writes{Inverses: []string{out.Commit}})
	if !c.Attributed || c.Commits != 1 {
		t.Fatalf("the combine is not proven as Biv's own: %+v", c)
	}
	if u := f.undo(c); u.Commit == "" || !slices.Equal(u.Files, []string{"other.txt", "same.txt"}) {
		t.Fatalf("undo %+v", u)
	}
	for _, name := range []string{"same.txt", "other.txt"} {
		if _, err := os.Lstat(filepath.Join(f.root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("undo left %s: %v", name, err)
		}
	}
}

func TestCombineNeverOverwritesTheFolder(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	k := f.combineKept(p, "page", "page", "biv page")
	f.put("page", "person edit")
	before := f.copyPerson()
	out, err := f.d.Combine(t.Context(), p, []string{k.Branch})
	if err != nil || out.Commit != "" || len(out.Combined) != 0 || !slices.Equal(out.Folder, []string{"page"}) || out.Reason != Overlap {
		t.Fatalf("combined %+v %v", out, err)
	}
	if f.copyPerson() != before || f.read("page") != "person edit" {
		t.Fatal("a refused combine changed the folder")
	}
	for _, branches := range [][]string{{"topic"}, {"biv/missing"}, {k.Branch, k.Branch}} {
		if _, err := f.d.Combine(t.Context(), p, branches); !errors.Is(err, ErrCombine) {
			t.Fatalf("%v: %v", branches, err)
		}
	}
	if f.copyPerson() != before {
		t.Fatal("a refused request changed the repository")
	}
}
