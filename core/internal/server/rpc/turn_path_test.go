package rpc

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestTurnStartTakesTheTerminalPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir()+":/usr/bin:/bin:/usr/sbin:/sbin")
	auth, dir := newScreens(t), t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{Directory: dir, Credentials: viewCredentials{}, Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			return provider.Turn{Text: "done"}, nil
		}},
	}}
	f, e, _ := durableScreen(t, auth, cfg)
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	a := f.dial(t, nil)
	th := invoke[p.ThreadResult](t, a, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "root"}).Thread
	terminal := "/terminal/bin:/usr/bin"
	r := invoke[p.TurnResult](t, a, "turn/start", p.TurnStartParams{Thread: th.ID, Text: "first", RequestKey: "first",
		Options: &p.TurnOptions{ExecutionPath: &terminal}})
	run := waitTurn(t, e, r.Turn.ID)
	if run.Request.ExecutionPath == nil || *run.Request.ExecutionPath != terminal || run.ExecutionPath == nil || *run.ExecutionPath != terminal {
		t.Fatalf("turn path %v (request %v), want %q", run.ExecutionPath, run.Request.ExecutionPath, terminal)
	}
}
