package rpc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func receiptHello(token string) p.InitializeParams {
	return p.InitializeParams{Protocol: p.Version, Credential: token, Features: p.Features}
}

type receiptVault struct {
	attendanceVault
	state credentials.ProbeState
}

func (v *receiptVault) Probe(context.Context, provider.Name, provider.AuthMode) credentials.ProbeResult {
	return credentials.ProbeResult{State: v.state}
}

func TestAdmissionReceiptWithoutRun(t *testing.T) {
	for _, tc := range []struct {
		reason string
		state  credentials.ProbeState
		route  string
	}{
		{"absent", credentials.ProbeAbsent, "openai"}, {"locked", credentials.ProbeLocked, "openai"},
		{"transient", "unavailable", "openai"}, {"unverifiable", credentials.ProbeUsable, "anthropic"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			vault := access.New(&receiptVault{state: tc.state}, nil)
			t.Cleanup(func() {
				if err := vault.Close(); err != nil {
					t.Error(err)
				}
			})
			if _, err := vault.Status(t.Context(), provider.OpenAI, provider.OAuth); err != nil {
				t.Fatal(err)
			}
			f, e, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: vault, Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{}}})
			if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: tc.route, Auth: "oauth", Model: "fixture"}); err != nil {
				t.Fatal(err)
			}
			keys := setupDecisionKeys(t, f, "reader")
			c := receiptPeer(t, f, keys.Task.Token)
			ws := matrixDir(t)
			th := invoke[p.ThreadResult](t, c, "thread/start", p.ThreadStartParams{Workspace: ws, Attendance: p.Unattended, RequestKey: "thread"}).Thread
			c.send(t, "turn", "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "turn", Text: "fixture", Loop: p.LoopRequest{Version: 1}})
			reply := c.recv(t)
			out, ok := p.AdmissionReceipt(reply.Error, th.ID)
			files, err := os.ReadDir(ws)
			if reply.ID != "turn" || !ok || out.Outcome != p.RunSignInRequired || p.ReceiptExit(out.Outcome) != 5 || out.Reason != tc.reason || out.Turn != "" || out.Hold != nil || len(e.List()) != 0 || err != nil || len(files) != 0 {
				t.Fatal(out, reply.Error, err)
			}
		})
	}
}

func receiptPeer(t *testing.T, f screenFixture, token string) viewPeer {
	t.Helper()
	c := attendancePeer(t, f)
	invoke[p.InitializeResult](t, c, "session/initialize", receiptHello(token))
	return c
}

func readReceipt(t *testing.T, f screenFixture, token string, id p.TurnID) p.TurnReceipt {
	t.Helper()
	c := receiptPeer(t, f, token)
	defer c.Close()
	return invoke[p.TurnReceipt](t, c, p.TurnReceiptMethod, p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve})
}

func TestReceiptCarriesUsage(t *testing.T) {
	m := matrixStart(t, existingBriefDir(t), p.Unattended, core.Config{}, provider.ToolCall{ID: "safe", Name: "write_file", Arguments: []byte(`{"path":"result","content":"yes"}`)})
	got := readReceipt(t, m.fixture, m.keys.Task.Token, p.TurnID(m.id))
	u, samples := got.Usage, func(c p.UsageCounter) int { return c.Reported + c.Unreported }
	if got.Outcome != p.RunDone || u == nil || u.Billing != "unmeasured" || u.HelperRuns != 0 || samples(u.Lead.Output) < 1 || samples(u.Helpers.Output) != 0 ||
		samples(u.Lead.Output)+samples(u.Other.Output) != samples(u.Total.Output) {
		t.Fatalf("receipt %+v usage: %+v", got, u)
	}
}

func verifyOriginal(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("file=%q err=%v", got, err)
	}
}

func reviewManager(t *testing.T, m matrixRun, ws string, a p.Approval) viewPeer {
	t.Helper()
	task := decisionPeer(t, m.fixture, m.keys.Task.Token)
	r := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Turn: p.TurnID(m.id), ID: a.ID})
	if r.Revision != a.Revision || r.SHA256 != a.SHA256 || r.Workspace != ws {
		t.Fatal(r)
	}
	return decisionPeer(t, m.fixture, p.PairingResponse(r.Challenge, ws, m.keys.Management.Token))
}

func TestUnattendedDecisionMatrix(t *testing.T) {
	t.Run("guarded", func(t *testing.T) {
		ws := matrixDir(t)
		t.Setenv("HOME", ws)
		path := filepath.Join(ws, ".zshrc")
		if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
			t.Fatal(err)
		}
		m := matrixStart(t, ws, p.Unattended, core.Config{}, provider.ToolCall{ID: "native", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"approved"}`)})
		id := p.TurnID(m.id)
		pending := readReceipt(t, m.fixture, m.keys.Task.Token, id)
		if pending.Outcome != p.RunNeedsOwner || p.ReceiptExit(pending.Outcome) != 3 || pending.Hold == nil || pending.Hold.ID == "" || pending.Cut != pending.Hold.Revision {
			t.Fatal(pending)
		}
		if err := m.task.Close(); err != nil {
			t.Fatal(err)
		}
		if got := readReceipt(t, m.fixture, m.keys.Task.Token, id); !reflect.DeepEqual(got, pending) {
			t.Fatal(got, pending)
		}
		a := p.Approval{ID: pending.Hold.ID, Revision: pending.Hold.Revision, SHA256: pending.Hold.SHA256}
		task := decisionPeer(t, m.fixture, m.keys.Task.Token)
		dec := p.ApprovalDecideParams{ID: a.ID, Revision: a.Revision, SHA256: a.SHA256, RequestKey: "dec", Decision: p.DecisionApprove}
		expectFault(t, task, "approval/decideProtected", dec, p.CodeBiv, "")
		m.manager = reviewManager(t, m, ws, a)
		bad := dec
		bad.SHA256 = "invalid"
		expectFault(t, m.manager, "approval/decideProtected", bad, p.CodeBiv, p.ErrConflict)
		verifyOriginal(t, path, "initial")
		m.decide(t, a, p.DecisionApprove)
		end := readReceipt(t, m.fixture, m.keys.Task.Token, id)
		if end.Outcome != p.RunDone || p.ReceiptExit(end.Outcome) != 0 || end.Hold != nil || !slices.Contains(end.Changes, ".zshrc") {
			t.Fatal(end)
		}
		verifyOriginal(t, path, "approved")
	})
	t.Run("optional-and-required", func(t *testing.T) {
		ws := existingBriefDir(t)
		m := matrixStart(t, ws, p.Unattended, core.Config{},
			provider.ToolCall{ID: "plan", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal_id":"g","goal":"fixture","for_whom":"team","done_when":["loaded"],"finish_ids":["load"],"files_estimate":1,"open_choices":["style","scope"],"choice_details":[{"choice_id":"style","class":"taste","provenance":"unresolved","reason":"style","recommended_option_id":"blue","dependent_paths":["view"]},{"choice_id":"scope","class":"scope","provenance":"unresolved","reason":"scope","recommended_option_id":"small","dependent_paths":["app"]}]}`)},
			provider.ToolCall{ID: "opt", Name: "ask_user", Arguments: []byte(`{"choice_id":"style","title":"Style","prompt":"Style?","required":false,"options":[{"id":"red","label":"Red"},{"id":"blue","label":"Blue"}]}`)},
			provider.ToolCall{ID: "req", Name: "ask_user", Arguments: []byte(`{"choice_id":"scope","title":"Scope","prompt":"Scope?","required":true,"options":[{"id":"small","label":"Small"},{"id":"large","label":"Large"}]}`)})
		id := p.TurnID(m.id)
		out := readReceipt(t, m.fixture, m.keys.Task.Token, id)
		if out.Hold == nil || out.Outcome != p.RunNeedsAnswer || p.ReceiptExit(out.Outcome) != 2 || len(out.OpenQuestions) != 1 || out.OpenQuestions[0].ID != out.Hold.ID || !slices.Equal(out.Assumptions, []p.ReceiptAssumption{{Choice: "style", Option: "blue"}}) {
			t.Fatal(out)
		}
		if err := m.task.Close(); err != nil {
			t.Fatal(err)
		}
		if got := readReceipt(t, m.fixture, m.keys.Task.Token, id); !reflect.DeepEqual(out, got) {
			t.Fatal(got)
		}
	})
	t.Run("prohibited-and-safe", func(t *testing.T) {
		ws := matrixDir(t)
		if err := os.WriteFile(filepath.Join(ws, "existing"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		helper := new(matrixNoHelper)
		m := matrixStart(t, ws, p.Unattended, core.Config{Helper: helper}, provider.ToolCall{ID: "no", Name: "computer_act", Arguments: []byte(`{}`)}, provider.ToolCall{ID: "safe", Name: "write_file", Arguments: []byte(`{"path":"result","content":"yes"}`)})
		out := readReceipt(t, m.fixture, m.keys.Task.Token, p.TurnID(m.id))
		_, events, _, err := m.engine.Snapshot(m.id, 0)
		if err != nil {
			t.Fatal(err)
		}
		refused := false
		for _, ev := range events {
			if ev.Approval != nil || ev.Hold != nil {
				t.Fatal(ev.Kind)
			}
			if msg := ev.Message; msg != nil && msg.ToolCallID == "safe" && msg.IsError {
				t.Fatal(msg.Content)
			}
			if msg := ev.Message; msg != nil && msg.ToolCallID == "no" {
				var x struct{ Refused string }
				refused = msg.IsError && json.Unmarshal([]byte(msg.Content), &x) == nil && x.Refused == "not_available"
			}
		}
		if !refused {
			t.Fatal("missing prohibited action refusal")
		}
		if out.Hold != nil || out.Outcome != p.RunDone || p.ReceiptExit(out.Outcome) != 0 || !slices.Equal(out.Changes, []string{"result"}) || helper.contacts.Load() != 0 {
			t.Fatal(out)
		}
	})
}
