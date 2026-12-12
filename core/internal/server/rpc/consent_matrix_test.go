package rpc

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type matrixRun struct {
	engine     *core.Engine
	id         core.RunID
	manager    viewPeer
	watch      viewPeer
	task       viewPeer
	fixture    screenFixture
	keys       control.SetupResult
	onQuestion func(p.Question)
}

func matrixStart(t *testing.T, ws string, attendance p.Attendance, cfg core.Config, calls ...provider.ToolCall) matrixRun {
	t.Helper()
	return matrixConfigured(t, ws, attendance, cfg, nil, calls...)
}

func matrixConfigured(t *testing.T, ws string, attendance p.Attendance, cfg core.Config, setup func(*core.Engine, *service.Threads), calls ...provider.ToolCall) matrixRun {
	t.Helper()
	brief := provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"save","for_whom":"requester","done_when":["saved"],"files_estimate":1}`)}
	calls = append([]provider.ToolCall{brief}, calls...)
	cfg.Directory, cfg.Credentials = t.TempDir(), attendanceCredentials(t)
	cfg.Backends = map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		if len(calls) == 0 {
			return provider.Turn{Text: "Done."}, nil
		}
		c := calls[0]
		calls = calls[1:]
		return provider.Turn{ToolCalls: []provider.ToolCall{c}}, nil
	}}}
	f, e, threads := durableScreen(t, newScreens(t), cfg)
	reads := 0
	if setup != nil {
		setup(e, threads)
		reads = 4
	}
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	keys := setupDecisionKeys(t, f, "matrix")
	task := attendancePeer(t, f)
	hello := decisionHello(keys.Task.Token)
	invoke[p.InitializeResult](t, task, "session/initialize", hello)
	m := matrixRun{engine: e, watch: decisionPeer(t, f, keys.Task.Token), task: task, fixture: f, keys: keys}
	if attendance == p.Attended {
		q := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: ws})
		m.manager = decisionPeer(t, f, p.PairingResponse(q.Challenge, ws, keys.Management.Token))
	}
	m.watch.attach(t, p.AttachParams{})
	th := invoke[p.ThreadResult](t, task, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "thread", Attendance: attendance}).Thread
	r := invoke[p.TurnResult](t, task, "turn/start", p.TurnStartParams{Thread: th.ID, Text: "save", RequestKey: "turn", Attendance: attendance, Loop: p.LoopRequest{Version: 1, Reads: reads}})
	m.id = core.RunID(r.Turn.ID)
	return m
}

func (m matrixRun) finish(t *testing.T, onAsk func(p.Approval)) []core.Event {
	t.Helper()
	for {
		msg := m.watch.recv(t)
		switch msg.Method {
		case "question/requested":
			var q p.QuestionChanged
			if err := json.Unmarshal(msg.Params, &q); err != nil {
				t.Fatal(err)
			}
			if m.onQuestion == nil {
				t.Fatalf("unexpected question %s", q.Question.ID)
			}
			m.onQuestion(q.Question)
		case "approval/requested":
			var a p.ApprovalChanged
			if err := json.Unmarshal(msg.Params, &a); err != nil {
				t.Fatal(err)
			}
			onAsk(a.Approval)
		case "turn/completed":
			_, ev, _, err := m.engine.Snapshot(m.id, 0)
			if err != nil {
				t.Fatal(err)
			}
			return ev
		}
	}
}

func (m matrixRun) decide(t *testing.T, a p.Approval, d p.Decision) {
	t.Helper()
	invoke[p.ApprovalResult](t, m.manager, "approval/decideProtected", p.ApprovalDecideParams{ID: a.ID, Revision: a.Revision, SHA256: a.SHA256, RequestKey: a.ID, Decision: d})
}

func existingBriefDir(t *testing.T) string {
	t.Helper()
	ws := matrixDir(t)
	if err := os.WriteFile(filepath.Join(ws, "seed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	return ws
}

func matrixDir(t *testing.T) string {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestConsentMatrixRow3Native(t *testing.T) {
	for _, which := range []string{"allowed", "denied", "refused", "expired", "changed"} {
		t.Run(which, func(t *testing.T) {
			ws := matrixDir(t)
			t.Setenv("HOME", ws)
			path := filepath.Join(ws, ".zshrc")
			if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
				t.Fatal(err)
			}
			var shift atomic.Int64
			cfg := core.Config{Clock: func() time.Time { return time.Now().Add(time.Duration(shift.Load())) }}
			attendance := p.Attended
			if which == "refused" {
				attendance = p.Unattended
			}
			m := matrixStart(t, ws, attendance, cfg, provider.ToolCall{ID: "native", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"approved"}`)})
			var approvals []p.Approval
			events := m.finish(t, func(a p.Approval) {
				approvals = append(approvals, a)
				switch which {
				case "allowed":
					m.decide(t, a, p.DecisionApprove)
				case "refused":
					pending := readReceipt(t, m.fixture, m.keys.Task.Token, p.TurnID(m.id))
					if pending.Outcome != p.RunNeedsOwner || pending.Hold == nil || pending.Hold.ID != a.ID || pending.Cut != a.Revision {
						t.Fatal(pending)
					}
					verifyOriginal(t, path, "initial")
					m.manager = reviewManager(t, m, ws, a)
					m.decide(t, a, p.DecisionDeny)
				case "denied":
					m.decide(t, a, p.DecisionDeny)
				case "expired":
					shift.Store(int64(48 * time.Hour))
					v, err := m.engine.Approvals(m.id)
					if err != nil || len(v) != 1 || v[0].State != "expired" {
						t.Fatalf("%v %v", v, err)
					}
				case "changed":
					if len(approvals) == 1 {
						if err := os.WriteFile(path, []byte("intervening"), 0600); err != nil {
							t.Fatal(err)
						}
						m.decide(t, a, p.DecisionApprove)
					} else {
						if a.ID == approvals[0].ID || a.SHA256 == approvals[0].SHA256 {
							t.Fatal("reused confirmation")
						}
						m.decide(t, a, p.DecisionDeny)
					}
				default:
					t.Fatalf("unexpected approval %s", a.ID)
				}
			})
			want := map[string]int{"allowed": 1, "denied": 1, "refused": 1, "expired": 1, "changed": 2}[which]
			effects, classified := 0, false
			for _, ev := range events {
				if ev.Action != nil && ev.Action.Class == "shell_startup" && ev.Action.ToolCallID == "native" {
					classified = true
				}
				if ev.File != nil && ev.Kind == "file_write_finished" && ev.File.Outcome == "applied" {
					effects++
				}
			}
			got, err := os.ReadFile(path)
			switch which {
			case "allowed":
				if err != nil || string(got) != "approved" || effects != 1 {
					t.Fatalf("%q %v %d", got, err, effects)
				}
			case "changed":
				if err != nil || string(got) != "intervening" || effects != 0 {
					t.Fatalf("%q %v %d", got, err, effects)
				}
			default:
				if err != nil || string(got) != "initial" || effects != 0 {
					t.Fatalf("%q %v %d", got, err, effects)
				}
			}
			if len(approvals) != want || !classified {
				t.Fatalf("approvals=%d want=%d classified=%t", len(approvals), want, classified)
			}
			if which == "refused" || which == "expired" {
				got := readReceipt(t, m.fixture, m.keys.Task.Token, p.TurnID(m.id))
				if got.Hold != nil || got.Outcome != p.RunDenied || p.ReceiptExit(got.Outcome) != 7 {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestConsentMatrixRow3Command(t *testing.T) {
	for _, which := range []string{"exited", "interrupted", "before-start", "unattended"} {
		t.Run(which, func(t *testing.T) {
			ws, home := matrixDir(t), matrixDir(t)
			t.Setenv("HOME", home)
			fake := filepath.Join(ws, "tee")
			script := "#!/bin/sh\nprintf changed > \"$1\"\n/bin/mv \"$3\" \"$3.saved\" && /bin/mkdir \"$3\"\n"
			if which == "interrupted" {
				script += "kill -TERM $$\n"
			}
			if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			argv := []string{fake}
			for _, name := range []string{".zshrc", ".bashrc", ".profile"} {
				path := filepath.Join(home, name)
				argv = append(argv, path)
				if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args, err := json.Marshal(map[string]any{"argv": argv})
			if err != nil {
				t.Fatal(err)
			}
			surface := p.Attended
			if which == "unattended" {
				surface = p.Unattended
			}
			m := matrixStart(t, ws, surface, core.Config{}, provider.ToolCall{ID: "external", Name: "run_command", Arguments: args})
			asks := 0
			events := m.finish(t, func(a p.Approval) {
				asks++
				if which == "unattended" {
					v := readReceipt(t, m.fixture, m.keys.Task.Token, p.TurnID(m.id))
					if v.Hold == nil || v.Outcome != p.RunNeedsOwner || v.Hold.ID != a.ID {
						t.Fatal(v)
					}
					for _, name := range argv[1:] {
						verifyOriginal(t, name, "initial")
					}
					m.manager = reviewManager(t, m, ws, a)
				}
				if which == "before-start" {
					if asks > 1 {
						m.decide(t, a, p.DecisionDeny)
						return
					}
					if err := os.WriteFile(argv[2], []byte("intervening"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				m.decide(t, a, p.DecisionApprove)
			})
			receipts := 0
			for _, ev := range events {
				if ev.Command == nil || ev.Command.Receipt.ToolCallID != "external" || ev.Command.Receipt.Outside == nil {
					continue
				}
				receipts++
				r := ev.Command.Receipt
				got := map[string]string{}
				for _, item := range r.Outside.Targets {
					got[item.Value] = item.State
				}
				want := which
				if which == "unattended" {
					want = "exited"
				}
				if r.Outcome != want || r.Outside.Itemized || len(r.Outside.Targets) != 3 || !maps.Equal(got, map[string]string{"~/.zshrc": "changed", "~/.bashrc": "unchanged", "~/.profile": "unknown"}) {
					t.Fatalf("outcome=%s targets=%+v", r.Outcome, r.Outside)
				}
			}
			if which == "before-start" {
				data, err := os.ReadFile(argv[1])
				if asks != 2 || receipts != 0 || err != nil || string(data) != "initial" {
					t.Fatalf("asks=%d receipts=%d file=%q err=%v", asks, receipts, data, err)
				}
			} else if asks != 1 || receipts != 1 {
				t.Fatalf("asks=%d receipts=%d", asks, receipts)
			}
		})
	}
}
