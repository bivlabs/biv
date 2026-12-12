package vcs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	t    *testing.T
	d    *systemGit
	root string
	g    git
}

func sandbox(t *testing.T) *fixture {
	t.Helper()
	d := New().(*systemGit)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	g, err := d.executable(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g.dir = root
	return &fixture{t, d, root, g}
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.g.bin, args...)
	cmd.Dir = f.root
	cmd.Env = []string{"PATH=" + f.g.path, "HOME=" + os.DevNull, "LC_ALL=C", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=", "GIT_AUTHOR_NAME=Fixture", "GIT_COMMITTER_NAME=Fixture", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid", "GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z"}
	o, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, o)
	}
	return strings.TrimSuffix(string(o), "\n")
}

func (f *fixture) put(path, text string) {
	f.t.Helper()
	name := filepath.Join(f.root, path)
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0644); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) start(id string) Point {
	f.t.Helper()
	p, err := f.d.Start(f.t.Context(), f.root, Turn{ID: id})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}
func (f *fixture) end(p Point, goal string, w Writes) Change {
	f.t.Helper()
	c, err := f.d.CommitTurn(f.t.Context(), p, goal, w)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}
func (f *fixture) undo(c Change) Undo {
	f.t.Helper()
	u, err := f.d.Revert(f.t.Context(), c)
	if err != nil {
		f.t.Fatal(err)
	}
	return u
}
func (f *fixture) base() {
	f.git("init", "--template=", "-b", "topic")
	f.put("page", "old")
	f.git("add", "page")
	f.git("commit", "-qm", "base")
}

func TestMissingGit(t *testing.T) {
	d := New().(*systemGit)
	d.lookup = func(string) (string, error) { return "", exec.ErrNotFound }
	if err := d.Detect(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	root := t.TempDir()
	if _, err := d.Start(t.Context(), root, Turn{ID: "a"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestFreshFolderAndIgnoredWrites(t *testing.T) {
	f := sandbox(t)
	f.put(".env.local", "private")
	p := f.start("new")
	if !p.Created || p.Branch != "main" || p.Head != "" || !slices.Equal(p.LeftOut, []string{".env.local"}) {
		t.Fatal(p)
	}
	f.put("node_modules/pkg/output", "skip")
	name := ":(glob) notes\nnew"
	f.put(name, "hello")
	c := f.end(p, strings.Repeat("색", 75), Writes{Files: map[string]Write{
		name: {After: imageOf("hello")}, "node_modules/pkg/output": {After: imageOf("skip")},
		".env.local": {Before: imageOf("private"), After: imageOf("private")},
	}})
	if !slices.Equal(c.LeftOut, []string{".env.local", "node_modules/pkg/output"}) || !slices.Equal(c.Files, []string{name}) || c.Commits != 1 {
		t.Fatal(c)
	}
	msg := f.git("show", "-s", "--format=%B")
	if !strings.HasPrefix(msg, strings.Repeat("색", 72)+"\n") || !strings.Contains(msg, "Biv-Turn: new") || !strings.Contains(msg, "notes\\nnew") {
		t.Fatal(msg)
	}
	u := f.undo(c)
	if u.Commit == "" || !slices.Equal(u.Files, []string{name}) {
		t.Fatal(u)
	}
	if _, err := os.Stat(filepath.Join(f.root, ".env.local")); err != nil {
		t.Fatal(err)
	}
}

func TestExistingBranchAndUserEdits(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.git("config", "user.name", "Repo Owner")
	f.git("config", "user.email", "owner@example.invalid")
	f.put("staged", "mine")
	f.git("add", "staged")
	f.put("page", "user edit")
	f.put("sub/note", "untracked")
	p, err := f.d.Start(t.Context(), filepath.Join(f.root, "sub"), Turn{ID: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Created || p.Root != f.root || p.Branch != "topic" || p.UserCommit == "" || p.UserCommit != p.Head {
		t.Fatal(p)
	}
	if got := f.git("show", "-s", "--format=%an <%ae>|%s"); !strings.HasPrefix(got, "Repo Owner <owner@example.invalid>|Your changes before Biv started") {
		t.Fatal(got)
	}
	f.put("page", "biv edit")
	u := f.undo(f.saveWrites(p, map[string]Write{"page": {Before: imageOf("user edit"), After: imageOf("biv edit")}}))
	if u.Commit == "" || f.git("status", "--porcelain") != "A  staged" || f.git("show", "HEAD:page") != "user edit" || f.git("show", ":staged") != "mine" || f.git("show", "HEAD:sub/note") != "untracked" || f.git("branch", "--show-current") != "topic" {
		t.Fatal(u)
	}
}

func TestHooksSigningAndFallbackIdentity(t *testing.T) {
	f := sandbox(t)
	f.base()
	f.git("config", "commit.gpgsign", "true")
	f.git("config", "gpg.program", "missing-signer")
	f.git("config", "core.hooksPath", "hooks")
	f.put("hooks/prepare-commit-msg", "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(filepath.Join(f.root, "hooks/prepare-commit-msg"), 0755); err != nil {
		t.Fatal(err)
	}
	conf := f.git("config", "--local", "--list")
	t.Setenv("GIT_DIR", filepath.Join(f.root, "bogus"))
	t.Setenv("GIT_AUTHOR_NAME", "ambient")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(f.root, "hostile"))
	f.put("hostile", "[user]\n name = Global\n email = global@example.invalid\n")
	p := f.start("t")
	f.put("page", "biv")
	u := f.undo(f.saveWrites(p, map[string]Write{"page": {Before: imageOf("old"), After: imageOf("biv")}}))
	if u.Commit == "" || f.git("show", "HEAD:page") != "old" {
		t.Fatal(u)
	}
	if got := f.git("show", "-s", "--format=%an <%ae>"); got != "Biv <biv@localhost>" {
		t.Fatal(got)
	}
	if got := f.git("config", "--local", "--list"); got != conf {
		t.Fatalf("config changed: %s", got)
	}
}

func TestOperationInProgressAndDetached(t *testing.T) {
	f := sandbox(t)
	f.base()
	for _, op := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "BISECT_START", "sequencer"} {
		t.Run(op, func(t *testing.T) {
			f.put(".git/"+op, "marker")
			if _, err := f.d.Start(t.Context(), f.root, Turn{ID: "op"}); err == nil || !strings.Contains(err.Error(), "in progress") {
				t.Fatal(err)
			}
			name := filepath.Join(f.root, ".git", op)
			if b, e := os.ReadFile(name); e != nil || string(b) != "marker" {
				t.Fatalf("marker changed: %q %v", b, e)
			}
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
		})
	}
	f.git("switch", "--detach")
	if _, err := f.d.Start(t.Context(), f.root, Turn{ID: "detached"}); err == nil || !strings.Contains(err.Error(), "detached") {
		t.Fatal(err)
	}
}

func TestBoundedGit(t *testing.T) {
	f := sandbox(t)
	f.put("blocked", "#!/bin/sh\nexec /bin/cat fifo\n")
	bin := filepath.Join(f.root, "blocked")
	if err := os.Chmod(bin, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "mkfifo", filepath.Join(f.root, "fifo"))
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	f.d.lookup = func(string) (string, error) { return bin, nil }
	f.d.timeout = 100 * time.Millisecond
	if _, err := f.d.Start(t.Context(), f.root, Turn{ID: "slow"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
