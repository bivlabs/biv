package tools_test

import (
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/tools"
)

func TestGitWorkTreeNamesTheRootAndBranch(t *testing.T) {
	workspace := searchWorkspace(t, map[string]string{"sub/a.txt": "a\n"})
	if root, branch, ok := tools.GitWorkTree(t.Context(), workspace); ok {
		t.Fatalf("a folder outside git reports a work tree: %q %q", root, branch)
	}
	git(t, workspace, "init", "-q", "-b", "trunk-7f3")
	if root, branch, ok := tools.GitWorkTree(t.Context(), filepath.Join(workspace, "sub")); !ok || root != workspace || branch != "trunk-7f3" {
		t.Fatalf("the work tree of a subfolder: %q %q %v", root, branch, ok)
	}
	git(t, workspace, "add", "-A")
	git(t, workspace, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "one")
	git(t, workspace, "checkout", "-q", "--detach")
	if _, branch, ok := tools.GitWorkTree(t.Context(), workspace); !ok || branch != "detached HEAD" {
		t.Fatalf("a detached HEAD: %q %v", branch, ok)
	}
}
