package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestSecondProtectedEffectNeedsNewDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	args := []byte(`{"path":".zshrc","content":"new"}`)
	calls := []provider.ToolCall{
		{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"replace file","for_whom":"requester","done_when":["saved"],"files_estimate":1}`)},
		{ID: "ordinary", Name: "edit_file", Arguments: []byte(`{"path":"note","old":"before","new":"after"}`)},
		{ID: "first", Name: "write_file", Arguments: args},
		{ID: "second", Name: "write_file", Arguments: args},
	}
	f := engineView(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		if len(calls) == 0 {
			return provider.Turn{Text: "Done"}, nil
		}
		next := calls[0]
		calls = calls[1:]
		return provider.Turn{ToolCalls: []provider.ToolCall{next}}, nil
	}})
	t.Setenv("HOME", f.workspace)
	note := filepath.Join(f.workspace, "note")
	if err := os.WriteFile(note, []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.workspace, ".zshrc")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RegisterThreads(f.server, f.view, service.NewThreads(f.engine, present.English)); err != nil {
		t.Fatal(err)
	}
	keys := setupDecisionKeys(t, f.screenFixture, "screen")
	watch := decisionPeer(t, f.screenFixture, keys.Task.Token)
	task := decisionPeer(t, f.screenFixture, keys.Task.Token)
	challenge := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: f.workspace})
	control := decisionPeer(t, f.screenFixture, p.PairingResponse(challenge.Challenge, f.workspace, keys.Management.Token))
	watch.attach(t, p.AttachParams{})
	req, err := core.ParseRequest(core.Request{RequestID: "bound", ClientID: keys.Task.Client.ID, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: "replace one file", Mode: "work", Workspace: f.workspace, MaxTokens: 128, MaxTurns: 8, Timeout: 10, AllowWrite: true, ApprovalPolicy: "ask_except_workspace_edit", Loop: core.LoopRequest{Version: 1, Reads: 4}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.engine.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	next := func() p.Approval {
		t.Helper()
		for {
			m := watch.recv(t)
			switch m.Method {
			case "approval/requested":
				var change p.ApprovalChanged
				if err := json.Unmarshal(m.Params, &change); err != nil {
					t.Fatal(err)
				}
				a := change.Approval
				if a.ID == "" || used[a.ID] || len(a.SHA256) != 64 {
					t.Fatalf("invalid or reused approval: %+v", a)
				}
				used[a.ID] = true
				return a
			case "turn/completed":
				t.Fatal("turn ended before a fresh decision")
			}
		}
	}
	decide := func(a p.Approval, decision p.Decision) {
		t.Helper()
		control.send(t, a.ID, "approval/decideProtected", p.ApprovalDecideParams{RequestKey: a.ID, ID: a.ID, Revision: a.Revision, SHA256: a.SHA256, Decision: decision})
		m := control.recv(t)
		if m.ID != a.ID || m.Error != nil {
			t.Fatalf("decision: %+v", m)
		}
	}
	decide(next(), p.DecisionApprove)
	second := next()
	if data, err := os.ReadFile(path); err != nil || string(data) != "new" {
		t.Fatalf("first write: %q %v", data, err)
	}
	changed := []byte("user")
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	decide(second, p.DecisionApprove)
	third := next()
	if third.SHA256 == second.SHA256 {
		t.Fatal("unchanged challenge digest")
	}
	decide(third, p.DecisionDeny)
	for watch.recv(t).Method != "turn/completed" {
	}
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	effects := 0
	for _, e := range events {
		if e.Kind == "file_write_finished" && e.File.Outcome == "applied" && e.File.Path == ".zshrc" {
			effects++
		}
	}
	data, err := os.ReadFile(path)
	if effects != 1 || err != nil || sha256.Sum256(data) != sha256.Sum256(changed) {
		t.Fatalf("effects=%d file=%q err=%v", effects, data, err)
	}
	if b, err := os.ReadFile(note); err != nil || string(b) != "after\n" {
		t.Fatalf("ordinary edit=%q err=%v", b, err)
	}
}
