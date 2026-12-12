package rpc

import (
	"context"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestTurnDiagnosticsNeedManagement(t *testing.T) {
	model := viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}}
	f, e, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: viewCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, err := core.ParseRequest(core.Request{RequestID: "diagnostics", Workspace: matrixDir(t), Prompt: "check",
		Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Mode: "work", MaxTurns: 2, MaxTokens: 100,
		Timeout: 10, MemoryScope: "workspace"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	id := p.TurnID(run.ID)
	if done := waitTurn(t, e, id); done.State != core.Completed {
		t.Fatal(done.State)
	}
	keys := setupDecisionKeys(t, f, "diagnostics")

	manage := attendancePeer(t, f)
	hello := invoke[p.InitializeResult](t, manage, "session/initialize", p.InitializeParams{Protocol: p.Version,
		Credential: keys.Management.Token, Features: p.Features})
	if len(hello.Features) != 0 {
		t.Fatal(hello.Features)
	}
	got := invoke[p.TurnDiagnostics](t, manage, p.TurnDiagnosticsMethod, p.TurnDiagnosticsParams{Turn: id})
	if got.Turn != id || got.State != string(core.Completed) || len(got.Log) == 0 || got.Failure != nil {
		t.Fatalf("%+v", got)
	}
	expectFault(t, manage, p.TurnDiagnosticsMethod, p.TurnDiagnosticsParams{Turn: "unknown"}, p.CodeBiv, p.ErrNotFound)

	task := attendancePeer(t, f)
	invoke[p.InitializeResult](t, task, "session/initialize", p.InitializeParams{Protocol: p.Version,
		Credential: keys.Task.Token, Features: p.Features})
	for _, turn := range []p.TurnID{id, "unknown"} {
		if fault := expectFault(t, task, p.TurnDiagnosticsMethod, p.TurnDiagnosticsParams{Turn: turn}, p.CodeBiv, ""); fault.Data != nil {
			t.Fatalf("%s: %+v", turn, fault)
		}
	}
}
