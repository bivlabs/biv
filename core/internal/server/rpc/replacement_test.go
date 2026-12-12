package rpc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/tools"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestReplacingPersonFileNeedsFreshConfirmation(t *testing.T) {
	const name = "report draft.txt"
	const write = `{"path":"report draft.txt","content":"new"}`
	calls := []provider.ToolCall{
		{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"revise report","for_whom":"team","done_when":["saved"],"files_estimate":1}`)},
		{ID: "deny", Name: "write_file", Arguments: []byte(write)},
		{ID: "approve", Name: "write_file", Arguments: []byte(write)},
	}
	f := engineView(t, viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		if len(calls) == 0 {
			return provider.Turn{Text: "Done."}, nil
		}
		call := calls[0]
		calls = calls[1:]
		return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
	}})
	path := filepath.Join(f.workspace, name)
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	wantBytes := func(text string) {
		t.Helper()
		if data, err := os.ReadFile(path); err != nil || string(data) != text {
			t.Fatalf("file=%q err=%v", data, err)
		}
	}
	put("person")
	if err := RegisterThreads(f.server, f.view, service.NewThreads(f.engine, present.English)); err != nil {
		t.Fatal(err)
	}
	keys := setupDecisionKeys(t, f.screenFixture, "screen")
	watch := decisionPeer(t, f.screenFixture, keys.Task.Token)
	challenge := invoke[p.ApprovalPairResult](t, watch, "approval/pair", p.ApprovalPairParams{Workspace: f.workspace})
	manager := decisionPeer(t, f.screenFixture, p.PairingResponse(challenge.Challenge, f.workspace, keys.Management.Token))
	watch.attach(t, p.AttachParams{})
	run, err := f.engine.Submit(t.Context(), core.Request{RequestID: "replace", ClientID: keys.Task.Client.ID, Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: "revise report", Mode: "work", Workspace: f.workspace, MaxTokens: 128, MaxTurns: 6, Timeout: 10, AllowWrite: true, ApprovalPolicy: "granted", Loop: core.LoopRequest{Version: 1, Reads: 4}})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	next := func() p.Approval {
		t.Helper()
		for {
			m := watch.recv(t)
			switch m.Method {
			case "turn/completed":
				t.Fatal("turn ended before replacement approval")
			case "approval/requested":
				var n p.ApprovalChanged
				if err := json.Unmarshal(m.Params, &n); err != nil {
					t.Fatal(err)
				}
				a := n.Approval
				if !core.IsProtectedApproval(a.ID) || seen[a.ID] || a.Effect != p.EffectIrreversible || a.Display.Summary != strconv.Quote(name) {
					t.Fatalf("unexpected approval: %+v", a)
				}
				seen[a.ID] = true
				return a
			}
		}
	}
	decide := func(a p.Approval, d p.Decision) {
		t.Helper()
		invoke[p.ApprovalResult](t, manager, "approval/decideProtected", p.ApprovalDecideParams{ID: a.ID, RequestKey: a.ID, Revision: a.Revision, SHA256: a.SHA256, Decision: d})
	}
	decide(next(), p.DecisionDeny)
	stale := next()
	wantBytes("person")
	put("user changed it")
	decide(stale, p.DecisionApprove)
	fresh := next()
	wantBytes("user changed it")
	if fresh.SHA256 == stale.SHA256 {
		t.Fatal("reused stale approval digest")
	}
	decide(fresh, p.DecisionApprove)
	for watch.recv(t).Method != "turn/completed" {
	}
	wantBytes("new")
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	for _, ev := range events {
		if ev.Kind == "file_write_finished" && ev.File.Outcome == "applied" {
			writes = append(writes, ev.File.ToolCallID)
		}
	}
	if len(writes) != 1 || writes[0] != "approve" {
		t.Fatalf("applied=%v", writes)
	}
}

func TestDeclaredReplacementBeforePairing(t *testing.T) {
	for _, attendance := range []p.Attendance{p.Attended, p.Unattended} {
		t.Run(string(attendance), func(t *testing.T) {
			auth := newScreens(t)
			var rounds atomic.Int32
			f, e, _ := durableScreen(t, auth, core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t),
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
					if rounds.Add(1) == 1 {
						return provider.Turn{ToolCalls: []provider.ToolCall{
							{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"revise","for_whom":"team","done_when":["saved"],"files_estimate":1}`)},
							{ID: "replace", Name: "write_file", Arguments: []byte(`{"path":"note","content":"new"}`)},
						}}, nil
					}
					return provider.Turn{Text: "Stopped."}, nil
				}}}})
			if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
				t.Fatal(err)
			}
			ws, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(ws, "note")
			if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			keys := setupDecisionKeys(t, f, "writer")
			peer := initializedAttendancePeer(t, f, keys.Task.Token)
			th := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{RequestKey: "thread", Workspace: ws, Attendance: attendance}).Thread
			turn := invoke[p.TurnResult](t, peer, "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "turn", Text: "revise", Loop: p.LoopRequest{Version: 1}})
			id := turn.Turn.ID
			pending := readReceipt(t, f, keys.Task.Token, id)
			if pending.Outcome != p.RunNeedsOwner || pending.Hold == nil || !core.IsProtectedApproval(pending.Hold.ID) || pending.Cut != pending.Hold.Revision {
				t.Fatal(pending)
			}
			run, events, _, err := e.EventBatch(core.RunID(id), 0)
			if err != nil {
				t.Fatal(err)
			}
			var approval p.Approval
			for _, ev := range events {
				if ev.File != nil {
					t.Fatalf("premature effect at %d: %s", ev.Sequence, ev.Kind)
				}
				if a := ev.Approval; a != nil && a.Danger.Class == tools.ReplaceFileClass && a.ID == pending.Hold.ID {
					approval = p.Approval{ID: a.ID, Revision: ev.Sequence, SHA256: a.SHA256}
				}
			}
			if run.Attendance != attendance || approval.ID == "" {
				t.Fatal(run.Attendance, approval)
			}
			verifyOriginal(t, path, "keep")
			m := matrixRun{id: run.ID, fixture: f, keys: keys}
			m.manager = reviewManager(t, m, ws, approval)
			m.decide(t, approval, p.DecisionApprove)
			_ = waitTurn(t, e, id)
			_, events, _, err = e.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			writes := 0
			for _, ev := range events {
				if ev.Kind == "file_write_finished" && ev.File.Outcome == "applied" && ev.File.ToolCallID == "replace" {
					writes++
				}
			}
			if writes != 1 {
				t.Fatalf("applied writes=%d", writes)
			}
			verifyOriginal(t, path, "new")
		})
	}
}
