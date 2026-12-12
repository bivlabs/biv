package vcs

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (f *fixture) trialEnded(p Point, id, name, file string) Kept {
	f.t.Helper()
	c := f.copyMake(p, id, name, Writes{})
	copyPut(f.t, c, file, name)
	return f.copyEnd(c, name)
}

func TestTrialsPutAwayOnlyWhatBivSaved(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	f.git("branch", "biv/static")
	mine := f.git("rev-parse", "biv/static")
	static := f.trialEnded(p, "trial-static", "static", "index.html")
	cards := f.trialEnded(p, "trial-cards", "cards", "index.html")
	app := f.trialEnded(p, "trial-app", "app", "app.js")
	for _, k := range []Kept{static, cards, app} {
		if k.Tip == "" || f.git("rev-parse", "refs/heads/"+k.Branch) != k.Tip {
			t.Fatalf("no saved tip recorded: %+v", k)
		}
	}
	if static.Branch != "biv/static-2" {
		t.Fatalf("the person's biv/static was reused: %+v", static)
	}
	theirs := f.git("commit-tree", "-p", app.Tip, "-m", "mine", app.Tip+"^{tree}")
	f.git("update-ref", "refs/heads/biv/app", theirs)
	if again, err := f.d.EndCopy(t.Context(), WorkCopy{ID: "trial-app", Root: f.root, Dir: filepath.Join(f.root, ".git", copiesDir, "trial-app", "files"), Base: p.Head, Branch: app.Branch}, "app"); err != nil || again.Tip != "" {
		t.Fatalf("a branch the person moved was recorded as Biv's: %+v %v", again, err)
	}
	person, current := f.copyPerson(), f.git("branch", "--show-current")

	moved, stayed, err := f.d.PutAway(t.Context(), f.root, "pick", []Kept{static, app, {Branch: current, Tip: f.git("rev-parse", current)}})
	want := []Removed{{Branch: "biv/static-2", Ref: "refs/biv/removed/pick/static-2", Tip: static.Tip}}
	if err != nil || !slices.Equal(moved, want) || !slices.Equal(stayed, []string{"biv/app", current}) {
		t.Fatalf("moved %+v stayed %v: %v", moved, stayed, err)
	}
	if f.git("for-each-ref", "--format=%(objectname)", "refs/heads/biv/static-2") != "" || f.git("rev-parse", want[0].Ref) != static.Tip {
		t.Fatal("the trial was not moved to its hidden ref")
	}
	hidden := want[0].Ref + " " + static.Tip + "\n"
	if f.git("rev-parse", "biv/static") != mine || f.git("rev-parse", "biv/app") != theirs || f.git("rev-parse", "biv/cards") != cards.Tip ||
		strings.Replace(f.copyPerson(), hidden, "", 1) != person {
		t.Fatal("putting a trial away touched something else")
	}

	back, err := f.d.Restore(t.Context(), f.root, moved[0])
	if err != nil || back != "biv/static-2" || f.git("rev-parse", back) != static.Tip || f.git("for-each-ref", "refs/biv/") != "" {
		t.Fatalf("restored %q: %v", back, err)
	}
	if _, err := f.d.Restore(t.Context(), f.root, moved[0]); !errors.Is(err, ErrTrial) {
		t.Fatalf("a trial was restored twice: %v", err)
	}

	later, _, err := f.d.PutAway(t.Context(), f.root, "later", []Kept{cards})
	if err != nil || len(later) != 1 {
		t.Fatalf("cards %+v: %v", later, err)
	}
	f.git("update-ref", "refs/biv/removed/manual/x", cards.Tip)
	head := f.git("rev-parse", "HEAD")
	stale := Removed{Branch: "biv/static-2", Ref: "refs/biv/removed/old/static-2", Tip: static.Tip}
	f.git("update-ref", stale.Ref, cards.Tip)
	deleted, err := f.d.Prune(t.Context(), f.root, append(later, Removed{Ref: "refs/heads/" + current, Tip: head}, stale))
	if err != nil || !slices.Equal(deleted, []string{later[0].Ref}) {
		t.Fatalf("pruned %v: %v", deleted, err)
	}
	if f.git("rev-parse", current) != head || f.git("rev-parse", "refs/biv/removed/manual/x") != cards.Tip || f.git("rev-parse", stale.Ref) != cards.Tip {
		t.Fatal("prune deleted a ref it had no record of, or one that changed")
	}
}

func TestTrialsCheckedOutStay(t *testing.T) {
	copyHome(t)
	f, p := copyRepository(t)
	static := f.trialEnded(p, "trial-static", "static", "index.html")
	cards := f.trialEnded(p, "trial-cards", "cards", "index.html")
	f.git("worktree", "add", filepath.Join(t.TempDir(), "look"), static.Branch)
	moved, stayed, err := f.d.PutAway(t.Context(), f.root, "pick", []Kept{static, cards})
	want := []Removed{{Branch: cards.Branch, Ref: "refs/biv/removed/pick/cards", Tip: cards.Tip}}
	if err != nil || !slices.Equal(moved, want) || !slices.Equal(stayed, []string{static.Branch}) {
		t.Fatalf("moved %+v stayed %v: %v", moved, stayed, err)
	}
	if f.git("rev-parse", "refs/heads/"+static.Branch) != static.Tip || f.git("for-each-ref", "refs/biv/removed/pick/static") != "" {
		t.Fatal("a checked-out trial branch was put away")
	}
}
