package vcs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func keepHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func (f *fixture) keep(p Point, name string, w Writes) Kept {
	f.t.Helper()
	k, err := f.d.Keep(f.t.Context(), p, name, w)
	if err != nil {
		f.t.Fatal(err)
	}
	return k
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, path))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func TestKeepSlug(t *testing.T) {
	for name, want := range map[string]string{
		"Login page!": "login-page", "--A__b--": "a-b", "로그인": "work", "": "work", "v2 API": "v2-api",
		strings.Repeat("ab ", 30): strings.Repeat("ab-", 13) + "a",
	} {
		if got := keepSlug(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestKeepTurnOnBranch(t *testing.T) {
	keepHome(t)
	f := sandbox(t)
	f.base()
	f.put("staged", "mine")
	f.git("add", "staged")
	p := f.start("keep")
	index := f.git("ls-files", "-s")
	f.put("page", "biv edit")
	f.put("new/added", "made")
	f.put("by-command", "out")
	w := Writes{Files: map[string]Write{
		"page": {Before: imageOf("old"), After: imageOf("biv edit")}, "new/added": {After: imageOf("made")},
	}}
	k := f.keep(p, "Login page!", w)
	if k.Branch != "biv/login-page" || !slices.Equal(k.Files, []string{"new/added", "page"}) ||
		!slices.Equal(k.LeftOut, []string{"by-command", "staged"}) || f.git("rev-parse", k.Branch) != p.Head {
		t.Fatalf("reservation %+v", k)
	}
	p.Keep = k.Branch
	c := f.end(p, "Add the login page", w)
	if c.Branch != k.Branch || c.Commits != 0 || !c.Attributed || c.Notice != "" || !slices.Equal(c.Files, k.Files) ||
		!slices.Equal(c.LeftOut, []string{"by-command", "staged"}) {
		t.Fatalf("change %+v", c)
	}
	files, trailer := f.git("ls-tree", "-r", "--name-only", k.Branch), f.git("log", "-1", "--format=%(trailers:key=Biv-Turn,valueonly)", k.Branch)
	if f.git("show", k.Branch+":page") != "biv edit" || f.git("show", k.Branch+":new/added") != "made" ||
		f.git("rev-parse", k.Branch+"^") != p.Head || files != "new/added\npage" || strings.TrimSpace(trailer) != "keep" {
		t.Fatalf("the branch does not hold exactly the turn's work on its start commit: files %q, trailer %q", files, trailer)
	}
	if f.git("rev-parse", "HEAD") != p.Head || f.git("branch", "--show-current") != "topic" || f.git("ls-files", "-s") != index ||
		f.read("page") != "old" || f.read("by-command") != "out" || f.git("status", "--porcelain") != "A  staged\n?? by-command" {
		t.Fatal("the person's checkout changed")
	}
	if _, err := os.Stat(filepath.Join(f.root, "new/added")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a kept new file stayed in the folder: %v", err)
	}
}

func TestKeepNameCollision(t *testing.T) {
	keepHome(t)
	f := sandbox(t)
	f.base()
	elsewhere := f.git("commit-tree", "-m", "elsewhere", "HEAD^{tree}")
	f.git("branch", "biv/notes", elsewhere)
	p := f.start("collide")
	if k := f.keep(p, "notes", Writes{}); k.Branch != "biv/notes-2" || f.git("rev-parse", "biv/notes") != elsewhere ||
		f.git("rev-parse", k.Branch) != p.Head {
		t.Fatalf("collision %+v", k)
	}
	for n := 3; n <= 9; n++ {
		f.git("branch", fmt.Sprintf("biv/notes-%d", n))
	}
	refs := f.git("for-each-ref", "--format=%(refname) %(objectname)")
	if _, err := f.d.Keep(t.Context(), p, "notes", Writes{}); !errors.Is(err, ErrKeep) {
		t.Fatal(err)
	}
	if f.git("for-each-ref", "--format=%(refname) %(objectname)") != refs {
		t.Fatal("a refused name changed a branch")
	}
}

func TestKeepRefusals(t *testing.T) {
	keepHome(t)
	t.Run("family branch", func(t *testing.T) {
		f := sandbox(t)
		f.base()
		f.git("branch", "biv")
		if _, err := f.d.Keep(t.Context(), f.start("family"), "notes", Writes{}); !errors.Is(err, ErrKeep) {
			t.Fatal(err)
		}
		if refs := f.git("for-each-ref", "--format=%(refname)", "refs/heads/"); refs != "refs/heads/biv\nrefs/heads/topic" {
			t.Fatal(refs)
		}
	})
	t.Run("outside git", func(t *testing.T) {
		f := sandbox(t)
		for _, p := range []Point{{}, {Root: f.root, Branch: "main", TurnID: "t"},
			{Root: f.root, Branch: "main", Head: strings.Repeat("a", 40), TurnID: "t"}} {
			if _, err := f.d.Keep(t.Context(), p, "notes", Writes{}); err == nil {
				t.Fatalf("kept outside a repository: %+v", p)
			}
		}
		if _, err := os.Stat(filepath.Join(f.root, ".git")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	})
}

func TestKeepNothingWhenUnproven(t *testing.T) {
	keepHome(t)
	for _, tc := range []struct {
		name, before, page string
		reason             Reason
		disturb            func(*fixture)
	}{
		{"edited after Biv", "old", "person edit", Uncertain, func(f *fixture) { f.put("page", "person edit") }},
		{"not from the start commit", "elsewhere", "biv edit", Uncertain, func(*fixture) {}},
		{"branch switched", "old", "biv edit", Moved, func(f *fixture) { f.git("switch", "-q", "-c", "other") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := sandbox(t)
			f.base()
			p := f.start("unproven")
			f.put("page", "biv edit")
			w := Writes{Files: map[string]Write{"page": {Before: imageOf(tc.before), After: imageOf("biv edit")}}}
			p.Keep = f.keep(p, "draft", w).Branch
			branch := p.Branch
			tc.disturb(f)
			if tc.reason == Moved {
				branch = "other"
			}
			c := f.end(p, "Draft", w)
			if c.Branch != "biv/draft" || c.Reason != tc.reason || c.Notice == "" || len(c.Files) != 0 || !slices.Contains(c.LeftOut, "page") {
				t.Fatalf("change %+v", c)
			}
			if f.git("for-each-ref", "refs/heads/biv/") != "" || f.read("page") != tc.page ||
				f.git("rev-parse", "HEAD") != p.Head || f.git("branch", "--show-current") != branch {
				t.Fatal("a refused keep changed the repository or the folder")
			}
		})
	}
	t.Run("nothing written", func(t *testing.T) {
		f := sandbox(t)
		f.base()
		p := f.start("empty")
		p.Keep = f.keep(p, "draft", Writes{}).Branch
		if c := f.end(p, "Nothing", Writes{}); c.Branch != "" || c.Notice != "" || f.git("for-each-ref", "refs/heads/biv/") != "" {
			t.Fatalf("change %+v", c)
		}
	})
}
