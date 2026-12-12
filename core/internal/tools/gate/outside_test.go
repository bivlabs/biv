package gate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestBackgroundDangerRequiresForeground(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	owner := processes.Owner{SessionID: "s", RunID: "r", Workspace: ws}
	rec, err := manager.Start(t.Context(), owner, processes.Start{RequestID: "shell", Argv: []string{"/bin/sh"}})
	if err != nil {
		t.Fatal(err)
	}
	ex := tools.Executor{Workspace: ws, Processes: manager, ProcessOwner: owner, Policy: tools.Policy{Exec: true}}
	calls := map[string]any{"process_start": map[string]any{"request_id": "start", "argv": []string{"/usr/bin/tee", path}}, "process_input": map[string]any{"request_id": "input", "id": rec.ID, "text": "printf fixture > \"$HOME/.zshrc\"\n"}}
	for name, args := range calls {
		b, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		call := provider.ToolCall{ID: name, Name: name, Arguments: b}
		g := Gate{BindConfirmations: true, Ports: Ports{Validate: func(provider.ToolCall) error { return nil }, WorkspaceGrant: func(string) registry.Grant { return registry.ExecGrant }, CheckGoal: func() error { return nil }, Assess: ex.Assess, RecordActions: func([]tools.Action, string, string) error { return nil }, AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error {
			t.Fatal("background request asked for approval")
			return nil
		}, Run: func(context.Context, provider.ToolCall) (string, error) {
			t.Fatal("background request dispatched")
			return "", nil
		}, Claim: func() (func(), error) { return func() {}, nil }}}
		result, err := g.Invoke(t.Context(), Policy{AllowExec: true, ApprovalPolicy: "granted"}, call)
		var why struct {
			Refused string
			Targets []tools.ActionTarget
		}
		if !errors.Is(err, tools.ErrPermission) || result.Attempted || json.Unmarshal([]byte(result.Output), &why) != nil || why.Refused != "foreground_required" || len(why.Targets) != 1 || why.Targets[0] != (tools.ActionTarget{Kind: "required_tool", Value: "run_command"}) {
			t.Fatalf("%s: %s %v", name, result.Output, err)
		}
	}
}
