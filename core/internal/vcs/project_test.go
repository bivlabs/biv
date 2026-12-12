package vcs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func projectGitIn(f *fixture, dir string, args ...string) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.g.bin, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + f.g.path, "HOME=" + os.DevNull, "LC_ALL=C", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=file", "GIT_AUTHOR_NAME=Fixture", "GIT_COMMITTER_NAME=Fixture", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid", "GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z"}
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func projectFolder(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProjectNamesEveryCopyOfARepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f := sandbox(t)
	f.base()
	f.put("site/index", "home")
	f.put("page", "newer")
	f.git("add", "page", "site/index")
	f.git("commit", "-qm", "second")
	ctx := t.Context()
	root, prefix, found := f.d.Project(ctx, f.root)
	if want := f.git("rev-list", "--max-parents=0", "HEAD"); !found || root != want || prefix != "" {
		t.Fatalf("repository = %q %q %v, want root %q", root, prefix, found, want)
	}
	clone, worktree := filepath.Join(projectFolder(t), "clone"), filepath.Join(projectFolder(t), "worktree")
	projectGitIn(f, f.root, "clone", "-q", f.root, clone)
	f.git("worktree", "add", "-q", worktree)
	for _, copy := range []string{clone, worktree} {
		if got, gotPrefix, ok := f.d.Project(ctx, copy); !ok || got != root || gotPrefix != "" {
			t.Fatalf("copy %s = %q %q %v, want %q", copy, got, gotPrefix, ok, root)
		}
	}
	for _, folder := range []string{filepath.Join(f.root, "site"), filepath.Join(clone, "site")} {
		if got, gotPrefix, ok := f.d.Project(ctx, folder); !ok || got != root || gotPrefix != "site/" {
			t.Fatalf("subfolder %s = %q %q %v", folder, got, gotPrefix, ok)
		}
	}
	other := projectFolder(t)
	projectGitIn(f, other, "init", "-q", "--template=", "-b", "main")
	if err := os.WriteFile(filepath.Join(other, "notes"), []byte("another project"), 0644); err != nil {
		t.Fatal(err)
	}
	projectGitIn(f, other, "add", "notes")
	projectGitIn(f, other, "commit", "-qm", "start")
	if got, _, ok := f.d.Project(ctx, other); !ok || got == root {
		t.Fatalf("unrelated repository = %q %v, shares %q", got, ok, root)
	}
	shallow, unborn, plain := filepath.Join(projectFolder(t), "shallow"), projectFolder(t), projectFolder(t)
	projectGitIn(f, f.root, "clone", "-q", "--depth", "1", "file://"+f.root, shallow)
	projectGitIn(f, unborn, "init", "-q", "--template=", "-b", "main")
	for _, folder := range []string{shallow, unborn, plain} {
		if got, gotPrefix, ok := f.d.Project(ctx, folder); ok || got != "" || gotPrefix != "" {
			t.Fatalf("%s named a project: %q %q", folder, got, gotPrefix)
		}
	}
}

func TestProjectLooksAgainOnlyAfterStartFindsNone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f := sandbox(t)
	looks := 0
	f.d.lookup = func(name string) (string, error) {
		if name == "git" {
			looks++
		}
		return exec.LookPath(name)
	}
	ctx := t.Context()
	f.put("page", "draft")
	if _, _, found := f.d.Project(ctx, f.root); found {
		t.Fatal("a plain folder named a project")
	}
	before := looks
	if _, _, found := f.d.Project(ctx, f.root); found || looks != before {
		t.Fatalf("looked again before the folder's next start: %d lookups", looks-before)
	}
	f.end(f.start("first"), "", Writes{})
	if _, _, found := f.d.Project(ctx, f.root); !found {
		t.Fatal("the first commit Start made did not name a project")
	}
	f.end(f.start("second"), "", Writes{})
	before = looks
	if _, _, found := f.d.Project(ctx, f.root); !found || looks != before {
		t.Fatalf("a found project was looked up again: %d lookups", looks-before)
	}
}
