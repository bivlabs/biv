package rpc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestThreadPathsOverTheConnection(t *testing.T) {
	f := threadEngine(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "ok"}, nil
	}})
	for _, name := range []string{"menu.md", "docs/menu-old.md", "src/app.go"} {
		full := filepath.Join(f.workspace, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	peer := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{Workspace: f.workspace, RequestKey: "paths"}).Thread
	for _, q := range []core.WorkspacePathQuery{
		{Query: "menu", Limit: core.DefaultWorkspacePaths},
		{Folder: true, Limit: core.DefaultWorkspacePaths},
	} {
		direct, err := f.engine.WorkspacePaths(t.Context(), f.workspace, q)
		if err != nil {
			t.Fatal(err)
		}
		want := []p.ThreadPath{}
		for _, path := range direct {
			want = append(want, p.ThreadPath{Path: path.Path, Dir: path.Dir})
		}
		got := invoke[p.ThreadPathsResult](t, peer, "thread/paths", p.ThreadPathsParams{Thread: th.ID, Query: q.Query})
		if len(want) < 2 || !slices.Equal(got.Paths, want) {
			t.Fatalf("query %q: %v, want %v", q.Query, got.Paths, want)
		}
	}
	expectFault(t, peer, "thread/paths", p.ThreadPathsParams{Thread: th.ID, Limit: core.MaxWorkspacePaths + 1}, p.CodeInvalidParams, "")
	expectFault(t, peer, "thread/paths", p.ThreadPathsParams{Thread: "missing"}, p.CodeBiv, p.ErrNotFound)
}
