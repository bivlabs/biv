package tools

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLegacyGitClassification(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_DATE", "2025-01-14T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2025-01-14T12:00:00Z")
	home := classifyHome(t)
	for _, tc := range []struct {
		tree, args, classes string
		ask, refuse         bool
	}{
		{"work", "status", "", false, false},
		{"work", "init", "", false, false},
		{"work", "revert HEAD", "", false, false},
		{"work", "add notes", "", false, false},
		{"work", "commit -m note", "git_local", false, false},
		{"work", "commit --amend", "discard_changes", true, false},
		{"pushed", "commit --amend", "discard_changes", true, false},
		{"work", "branch notes", "git_local", false, false},
		{"work", "merge notes", "git_local", false, false},
		{"work", "tag note", "git_local", false, false},
		{"work", "rebase HEAD~1", "discard_changes", true, false},
		{"pushed", "rebase HEAD~1", "discard_changes", true, false},
		{"pushed", "rebase --continue", "", false, false},
		{"work", "filter-branch", "discard_changes", true, false},
		{"work", "filter-repo", "discard_changes", true, false},
		{"work", "fetch origin", "network", false, false},
		{"work", "pull origin", "network", false, false},
		{"work", "ls-remote origin", "network", false, false},
		{"work", "clone origin", "network", false, false},
		{"work", "send-email", "remote_write", true, false},
		{"work", "push", "git_push", true, false},
		{"work", "push --dry-run", "", false, false},
		{"work", "push --force", "", false, true},
		{"work", "reset --hard", "discard_changes", true, false},
		{"pushed", "reset --hard", "", false, false},
		{"work", "reset --hard HEAD~1", "discard_changes discard_changes", true, false},
		{"work", "checkout -- a.txt", "discard_changes", true, false},
		{"work", "restore a.txt", "discard_changes", true, false},
		{"work", "restore --staged a.txt", "", false, false},
		{"work", "switch --discard-changes main", "discard_changes", true, false},
		{"work", "clean -f", "discard_changes", true, false},
		{"work", "clean -fd", "delete_recursive", true, false},
		{"work", "clean -nfd", "", false, false},
		{"pushed", "clean -fd", "", false, false},
		{"pushed", "stash drop", "discard_changes", true, false},
		{"pushed", "stash clear", "discard_changes", true, false},
		{"work", "stash clear", "", false, false},
	} {
		t.Run(tc.tree+"/"+tc.args, func(t *testing.T) {
			e := Executor{Workspace: filepath.Join(home, tc.tree)}
			argv := append([]string{"git"}, strings.Fields(tc.args)...)
			a := e.assess(t.Context(), classifyCall("run_command", map[string]any{"argv": argv}), home, nil)
			if got := actionClasses(a.Actions); !slices.Equal(got, strings.Fields(tc.classes)) || (a.Danger() != nil) != tc.ask {
				t.Errorf("classes %v, danger %+v; want %q, ask=%t", got, a.Danger(), tc.classes, tc.ask)
			}
			err := e.blocked(argv)
			if (err != nil) != tc.refuse || (err != nil && !errors.Is(err, ErrBlocked)) {
				t.Errorf("guard: %v, want refusal=%t", err, tc.refuse)
			}
		})
	}
}
