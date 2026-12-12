package vcs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestModelCommitsAndLaterUserEdits(t *testing.T) {
	f := sandbox(t)
	f.base()
	p := f.start("build")
	f.put("page", "made by command")
	f.git("commit", "-qam", "manual")
	f.put("other", "made by turn")
	head := f.git("rev-parse", "HEAD")
	c := f.saveWrites(p, map[string]Write{"other": {After: imageOf("made by turn")}})
	if c.Commits != 0 || c.Reason != Uncertain || f.git("rev-parse", "HEAD") != head {
		t.Fatal(c)
	}
	f.put("later", "user edit")
	second := f.start("undo")
	u := f.undo(c)
	if second.UserCommit == "" || u.Commit != "" || u.Reason != Uncertain || f.git("show", "HEAD:page") != "made by command" ||
		f.git("show", "HEAD:other") != "made by turn" || f.git("show", "HEAD:later") != "user edit" || f.git("rev-parse", "HEAD") != second.Head || f.git("rev-parse", "HEAD^") != head {
		t.Fatal(second, u)
	}
}

func TestHistoryRewrite(t *testing.T) {
	f := sandbox(t)
	f.base()
	p := f.start("rewrite")
	f.put("page", "amended")
	f.git("commit", "--amend", "-qam", "rewrite\n\nBiv-Turn: rewrite")
	f.put("more", "final")
	before := f.git("rev-parse", "HEAD")
	c := f.saveWrites(p, map[string]Write{"more": {After: imageOf("final")}})
	if c.Reason != Uncertain || c.Attributed || c.Commits != 0 || len(c.TrailerMatches) != 0 || f.git("status", "--porcelain") != "?? more" {
		t.Fatal(c)
	}
	if u := f.undo(c); u.Commit != "" || f.git("rev-parse", "HEAD") != before {
		t.Fatal(u)
	}
}

func TestUnreceiptedMergeKeepsBothParents(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.git("switch", "-qc", "feature")
	f.put("feature", "added")
	f.git("add", "feature")
	f.git("commit", "-qm", "feature")
	f.git("switch", "-q", "topic")
	p := f.start("merge")
	f.put("page", "after start")
	f.git("commit", "-qam", "page")
	f.git("merge", "--no-ff", "-m", "merge feature", "feature")
	head := f.git("rev-parse", "HEAD")
	parents := f.git("rev-list", "--parents", "-1", head)
	c := f.end(p, "Merge feature", Writes{})
	if c.Commits != 0 || c.Reason != Uncertain {
		t.Fatal(c)
	}
	u := f.undo(c)
	if u.Commit != "" || u.Reason != Uncertain || f.git("rev-list", "--parents", "-1", "HEAD") != parents ||
		f.git("show", "HEAD:feature") != "added" || f.git("show", "HEAD:page") != "after start" {
		t.Fatal(u)
	}
}

func TestRevertConflictPreservesEntireTree(t *testing.T) {
	f := sandbox(t)
	f.base()
	earlier := f.start("earlier")
	f.put("page", "Biv edit")
	original := f.saveWrites(earlier, map[string]Write{"page": {Before: imageOf("old"), After: imageOf("Biv edit")}})
	p := f.start("change")
	inverse := f.undo(original)
	f.put("second", "also changed")
	c := f.end(p, "Change two files", Writes{Inverses: []string{inverse.Commit}, Files: map[string]Write{"second": {After: imageOf("also changed")}}})
	if c.Commits != 2 || !c.Attributed {
		t.Fatal(c)
	}
	f.put("page", "later edit")
	f.git("commit", "-qam", "later")
	head := f.git("rev-parse", "HEAD")
	trees := f.git("worktree", "list", "--porcelain")
	u := f.undo(c)
	if u.Reason != Overlap || len(u.Choices) != 3 || !slices.Equal(u.Conflicts, []string{"page"}) || u.Commit != "" || f.git("status", "--porcelain") != "" || f.git("rev-parse", "HEAD") != head || f.git("worktree", "list", "--porcelain") != trees {
		t.Fatal(u)
	}
	b, err := os.ReadFile(filepath.Join(f.root, "second"))
	if err != nil || string(b) != "also changed" {
		t.Fatal(b, err)
	}
}

func TestEmptyTurnAndLegacy(t *testing.T) {
	f := sandbox(t)
	f.base()
	p := f.start("empty")
	c := f.end(p, "Answer only", Writes{})
	if c.Commits != 0 || c.End != p.Head || c.Notice != "" || len(c.Files) != 0 {
		t.Fatal(c)
	}
	if u := f.undo(c); u.Commit != "" || u.Reason != "" || f.git("rev-parse", "HEAD") != p.Head {
		t.Fatal(u)
	}
	if u := f.undo(Change{}); u.Commit != "" || u.Reason != Uncertain || f.git("rev-parse", "HEAD") != p.Head {
		t.Fatal(u)
	}
}

func TestUndoDoesNotOverwriteIgnoredReplacement(t *testing.T) {
	f := sandbox(t)
	f.base()
	p := f.start("delete")
	if err := os.Remove(filepath.Join(f.root, "page")); err != nil {
		t.Fatal(err)
	}
	c := f.saveWrites(p, map[string]Write{"page": {Before: imageOf("old")}})
	f.put(".git/info/exclude", "page\n")
	f.put("page", "local replacement")
	if u := f.undo(c); u.Commit != "" || u.Reason != Overlap || !slices.Equal(u.Conflicts, []string{"page"}) {
		t.Fatal(u)
	}
	got, err := os.ReadFile(filepath.Join(f.root, "page"))
	if err != nil || string(got) != "local replacement" || f.git("rev-parse", "HEAD") != c.End {
		t.Fatal(string(got), err)
	}
}

func TestChildrenShareParentRange(t *testing.T) {
	f := sandbox(t)
	f.base()
	p := f.start("parent")
	f.put("page", "parent")
	child, err := f.d.Start(t.Context(), f.root, Turn{ID: "child", ParentID: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	f.put("child", "child")
	if c := f.saveWrites(child, map[string]Write{"child": {After: imageOf("child")}}); child.Root != "" || c.Commits != 0 || f.git("rev-parse", "HEAD") != p.Head {
		t.Fatal(child, c)
	}
	c := f.saveWrites(p, map[string]Write{"child": {After: imageOf("child")}, "page": {Before: imageOf("old"), After: imageOf("parent")}})
	if c.Commits != 1 || !slices.Equal(c.Files, []string{"child", "page"}) {
		t.Fatal(c)
	}
}

func TestOverlappingTurns(t *testing.T) {
	f := sandbox(t)
	f.base()
	a := f.start("a")
	f.put("a", "partial")
	b := f.start("b")
	if b.UserCommit != "" || b.Head != a.Head {
		t.Fatal(b)
	}
	f.put("b", "second")
	f.put("mine", "staged by the person")
	f.git("add", "mine")
	type result struct {
		c Change
		e error
	}
	done := make(chan result, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, p := range []Point{a, b} {
		data := "partial"
		if p.TurnID == b.TurnID {
			data = "second"
		}
		go func() {
			c, e := f.d.CommitTurn(ctx, p, p.TurnID, Writes{Files: map[string]Write{p.TurnID: {After: imageOf(data)}}})
			done <- result{c, e}
		}()
	}
	for range 2 {
		var r result
		select {
		case r = <-done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if r.e != nil || r.c.Commits != 1 || !slices.Equal(r.c.Files, []string{r.c.Point.TurnID}) || f.git("rev-parse", r.c.End+"^") != r.c.Start {
			t.Fatal(r)
		}
	}
	if f.git("status", "--porcelain") != "A  mine" || f.git("show", ":mine") != "staged by the person" || f.git("ls-tree", "--name-only", "HEAD") != "a\nb\npage" {
		t.Fatal("overlapping edits lost")
	}
}
