package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func gitLossFolders(t *testing.T, config func(outside string) string) (home, work, outside string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, outside = filepath.Join(home, "work"), filepath.Join(home, "outside")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CEILING_DIRECTORIES", home)
	classifyPut(t, filepath.Join(home, "gitconfig"), config(outside))
	classifyPut(t, filepath.Join(work, "a.txt"), "a\n")
	classifyPut(t, filepath.Join(outside, "o.txt"), "o\n")
	return home, work, outside
}

func gitLossRun(argv ...string) provider.ToolCall {
	return classifyCall("run_command", map[string]any{"argv": argv})
}

func TestGitLossAsksBeforeLosingWork(t *testing.T) {
	git := func(words ...string) []string { return append([]string{"git"}, words...) }
	chain := func(depth int) []string {
		words := []string{"git"}
		for i := 1; i <= depth; i++ {
			next := fmt.Sprint("a", i+1)
			if i == depth {
				next = "status"
			}
			words = append(words, "-c", fmt.Sprintf("alias.a%d=%s", i, next))
		}
		return append(words, "a1")
	}
	branch := func(value string) []ActionTarget { return []ActionTarget{{Kind: "branch", Value: value}} }
	for _, loop := range []bool{false, true} {
		t.Run(fmt.Sprint("loop=", loop), func(t *testing.T) {
			home, work, _ := gitLossFolders(t, func(outside string) string {
				return "[alias]\n\tnuke = branch -D\n\tgone = \"!rm -r " + outside + "\"\n\tspin = !git spin\n"
			})
			revert := []string{"git_local"}
			if !loop {
				revert = nil
			}
			for _, c := range []struct {
				name    string
				argv    []string
				classes []string
				targets []ActionTarget
			}{
				{"delete a branch", git("branch", "-D", "feature"), []string{"discard_changes"}, branch("feature")},
				{"delete a merged branch", git("branch", "-d", "feature"), []string{"discard_changes"}, branch("feature")},
				{"combined letters", git("branch", "-fD", "feature"), []string{"discard_changes"}, branch("feature")},
				{"abbreviated option", git("branch", "--del", "feature"), []string{"discard_changes"}, branch("feature")},
				{"remote-tracking branch", git("branch", "-d", "-r", "origin/x"), []string{"discard_changes"}, branch("refs/remotes/origin/x")},
				{"rename", git("branch", "-m", "old", "new"), []string{"discard_changes"}, []ActionTarget{{Kind: "branch", Value: "old"}, {Kind: "branch", Value: "new"}}},
				{"force rename", git("branch", "-M", "new"), []string{"discard_changes"}, branch("new")},
				{"force copy", git("branch", "-C", "main", "copy"), []string{"discard_changes"}, nil},
				{"force move", git("branch", "-f", "feature", "HEAD~1"), []string{"discard_changes"}, branch("feature")},
				{"delete a tag", git("tag", "-d", "v1"), []string{"discard_changes"}, []ActionTarget{{Kind: "tag", Value: "v1"}}},
				{"overwrite a tag", git("tag", "-fa", "v1", "-m", "x"), []string{"discard_changes"}, []ActionTarget{{Kind: "tag", Value: "v1"}}},
				{"reset a branch by checkout", git("checkout", "-B", "main"), []string{"discard_changes"}, branch("main")},
				{"reset a branch by switch", git("switch", "-C", "main"), []string{"discard_changes"}, branch("main")},
				{"amend", git("commit", "--amend", "-m", "x"), []string{"discard_changes"}, nil},
				{"abbreviated amend", git("commit", "--am", "-m", "x"), []string{"discard_changes"}, nil},
				{"rebase", git("rebase", "main"), []string{"discard_changes"}, nil},
				{"reset to a commit", git("reset", "HEAD~1"), []string{"discard_changes"}, nil},
				{"abbreviated hard reset", git("reset", "--har"), []string{"discard_changes"}, nil},
				{"forced checkout in a cluster", git("checkout", "-qf"), []string{"discard_changes"}, nil},
				{"restore", git("restore", "a.txt"), []string{"discard_changes"}, nil},
				{"abbreviated clean", git("clean", "--forc"), []string{"discard_changes"}, nil},
				{"clear stashes", git("stash", "clear"), []string{"discard_changes"}, nil},
				{"expire the reflog", git("reflog", "expire", "--expire=now", "--all"), []string{"discard_changes"}, nil},
				{"delete a ref", git("update-ref", "-d", "refs/heads/x"), []string{"discard_changes"}, branch("x")},
				{"prune by gc", git("gc", "--prune=now"), []string{"discard_changes"}, nil},
				{"prune", git("prune"), []string{"discard_changes"}, nil},
				{"remove a changed worktree", git("worktree", "remove", "--force", "../wt"), []string{"discard_changes"}, []ActionTarget{{Kind: "path", Value: "~/wt"}}},
				{"filter history", git("filter-branch"), []string{"discard_changes"}, nil},
				{"force remove", git("rm", "-f", "a.txt"), []string{"discard_changes"}, []ActionTarget{{Kind: "path", Value: "a.txt"}}},
				{"force remove in a cluster", git("rm", "-rf", "a.txt"), []string{"discard_changes"}, []ActionTarget{{Kind: "path", Value: "a.txt"}}},
				{"abbreviated force remove", git("rm", "--forc", "a.txt"), []string{"discard_changes"}, []ActionTarget{{Kind: "path", Value: "a.txt"}}},
				{"another folder", git("-C", "sub", "branch", "-D", "x"), []string{"discard_changes"}, branch("x")},
				{"git-dir as the next word", git("--git-dir", "x", "branch", "-D", "y"), []string{"discard_changes"}, branch("y")},
				{"work-tree as the next word", git("--work-tree", ".", "reset", "--hard"), []string{"discard_changes"}, nil},
				{"config option", git("-c", "user.name=x", "branch", "-D", "y"), []string{"discard_changes"}, branch("y")},
				{"alias in the call", git("-c", "alias.wipe=branch -D", "wipe", "x"), []string{"discard_changes"}, branch("x")},
				{"alias in the config", git("nuke", "x"), []string{"discard_changes"}, branch("x")},
				{"shell alias", git("gone"), []string{"delete_recursive"}, []ActionTarget{{Kind: "path", Value: "~/outside", Count: 1}}},
				{"shell alias calling itself", git("spin"), []string{"discard_changes"}, nil},
				{"alias five deep", chain(5), []string{"discard_changes"}, nil},
				{"alias from the environment", git("--config-env=alias.x=GIT_LOSS_ALIAS", "x"), []string{"discard_changes"}, nil},
				{"after env", []string{"env", "git", "branch", "-D", "x"}, []string{"discard_changes"}, branch("x")},
				{"in shell text", []string{"/bin/sh", "-c", "git branch -D x"}, []string{"discard_changes"}, branch("x")},
				{"list branches", git("branch"), []string{"git_local"}, nil},
				{"list all branches", git("branch", "-a"), []string{"git_local"}, nil},
				{"list by option", git("branch", "--list"), []string{"git_local"}, nil},
				{"create a branch", git("branch", "feature"), []string{"git_local"}, nil},
				{"copy a branch", git("branch", "-c", "main", "copy"), []string{"git_local"}, nil},
				{"copy by option", git("branch", "--copy", "main", "copy"), []string{"git_local"}, nil},
				{"list tags", git("tag"), []string{"git_local"}, nil},
				{"create a tag", git("tag", "v1"), []string{"git_local"}, nil},
				{"tag message like an option", git("tag", "-a", "v1", "-m", "-fixed"), []string{"git_local"}, nil},
				{"list tags by option", git("tag", "-l"), []string{"git_local"}, nil},
				{"merge", git("merge", "feature"), []string{"git_local"}, nil},
				{"commit", git("commit", "-m", "x"), []string{"git_local"}, nil},
				{"revert", git("revert", "HEAD"), revert, nil},
				{"log", git("log"), nil, nil},
				{"status", git("status"), nil, nil},
				{"diff", git("diff"), nil, nil},
				{"switch branches", git("checkout", "main"), nil, nil},
				{"create by checkout", git("checkout", "-b", "new"), nil, nil},
				{"unstage", git("restore", "--staged", "a.txt"), nil, nil},
				{"unstage by letter", git("restore", "-S", "a.txt"), nil, nil},
				{"abort a rebase", git("rebase", "--abort"), nil, nil},
				{"gc", git("gc"), nil, nil},
				{"gc without pruning", git("gc", "--no-prune"), nil, nil},
				{"prune dry run", git("prune", "-n"), nil, nil},
				{"show the reflog", git("reflog"), nil, nil},
				{"remove a clean worktree", git("worktree", "remove", "../wt"), nil, nil},
				{"harmless alias", git("-c", "alias.st=status", "st"), nil, nil},
				{"alias four deep", chain(4), nil, nil},
				{"command found elsewhere", git("lfs", "pull"), nil, nil},
				{"remove", git("rm", "a.txt"), nil, nil},
				{"remove from the index", git("rm", "--cached", "a.txt"), nil, nil},
				{"force remove from the index", git("rm", "-f", "--cach", "a.txt"), nil, nil},
				{"force remove dry run", git("rm", "-nf", "a.txt"), nil, nil},
			} {
				t.Run(c.name, func(t *testing.T) {
					a := Executor{Workspace: work, RecordGitRevert: loop}.assess(t.Context(), gitLossRun(c.argv...), home, nil)
					got := actionClasses(a.Actions)
					if !slices.Equal(got, c.classes) {
						t.Fatalf("classes %v, want %v: %+v", got, c.classes, a.Actions)
					}
					asks := len(c.classes) > 0 && c.classes[0] != "git_local"
					if (a.Danger() != nil) != asks {
						t.Fatalf("danger %+v, want asking %t", a.Danger(), asks)
					}
					if c.targets != nil && !slices.Equal(a.Actions[0].Targets, c.targets) {
						t.Fatalf("targets %+v, want %+v", a.Actions[0].Targets, c.targets)
					}
				})
			}
		})
	}
}

func TestGitLossGuardReadsGitOptions(t *testing.T) {
	_, work, _ := gitLossFolders(t, func(string) string { return "" })
	e := Executor{Workspace: work}
	for argv, refused := range map[string]bool{
		"git --git-dir x push --force":           true,
		"git --work-tree x push -f":              true,
		"git --namespace n push origin +main":    true,
		"git -C x --git-dir=y push --force":      true,
		"git --git-dir x push":                   false,
		"git --git-dir x log --force-with-lease": false,
	} {
		err := e.blocked(strings.Fields(argv))
		if (err != nil) != refused || err != nil && !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: guard %v, want refusal %t", argv, err, refused)
		}
	}
}

func TestGitLossCleanCountsIgnoredFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	home := classifyHome(t)
	pushed := filepath.Join(home, "pushed")
	classifyPut(t, filepath.Join(pushed, "node_modules", "m.js"), "m\n")
	e := Executor{Workspace: pushed}
	for argv, want := range map[string]string{"git clean -fd": "", "git clean -fdx": "delete_recursive"} {
		got := actionClasses(e.assess(t.Context(), gitLossRun(strings.Fields(argv)...), home, nil).Actions)
		if !slices.Equal(got, strings.Fields(want)) {
			t.Errorf("%s: classes %v, want %q", argv, got, want)
		}
	}
}

func TestGitLossApprovalGoesStaleWhenARefMoves(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	home := classifyHome(t)
	work := filepath.Join(home, "work")
	classifyGit(t, work, "branch", "feature")
	e := Executor{Workspace: work}
	for _, change := range []struct {
		name  string
		call  provider.ToolCall
		apply func()
	}{
		{"the branch moved", gitLossRun("git", "branch", "-D", "feature"), func() { classifyGit(t, work, "branch", "-f", "feature", "HEAD~1") }},
		{"a new commit", gitLossRun("git", "commit", "--amend", "-m", "x"), func() { classifyGit(t, work, "commit", "-q", "--allow-empty", "-m", "more") }},
	} {
		before := e.assess(t.Context(), change.call, home, nil)
		if before.Danger() == nil || !before.Same(e.assess(t.Context(), change.call, home, nil)) {
			t.Fatalf("%s: the call does not ask, or differs unchanged: %+v", change.name, before.Actions)
		}
		change.apply()
		if before.Same(e.assess(t.Context(), change.call, home, nil)) {
			t.Errorf("%s left the assessment the same", change.name)
		}
	}
}
