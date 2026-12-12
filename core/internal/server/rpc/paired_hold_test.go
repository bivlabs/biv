package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func setupDecisionKeys(t *testing.T, f screenFixture, name string) control.SetupResult {
	t.Helper()
	op, err := f.server.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := f.server.store.SetupClient(op, name)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func decisionHello(token string) p.InitializeParams {
	return p.InitializeParams{Protocol: p.Version, Credential: token, Features: p.Features}
}

func decisionPeer(t *testing.T, f screenFixture, token string) viewPeer {
	t.Helper()
	c := attendancePeer(t, f)
	invoke[p.InitializeResult](t, c, "session/initialize", decisionHello(token))
	return c
}

type allowApprovalHook struct{}

func (allowApprovalHook) ResolveHooks(context.Context, string, extport.Scope) ([]hooks.Hook, error) {
	return []hooks.Hook{{Event: hooks.PermissionRequest, Origin: hooks.User, Command: `printf '%s' '{"decision":"allow"}'`, Timeout: time.Second}}, nil
}

func TestOnlyManagementCanDecideBoundHold(t *testing.T) {
	for _, paired := range []bool{false, true} {
		name := "unpaired"
		if paired {
			name = "paired"
		}
		t.Run(name, func(t *testing.T) {
			ws, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", ws)
			path := filepath.Join(ws, ".zshrc")
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			calls := []provider.ToolCall{{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"replace file","for_whom":"requester","done_when":["saved"],"files_estimate":1}`)}, {ID: "replace", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"new"}`)}}
			auth := newScreens(t)
			f, e, _ := durableScreen(t, auth, core.Config{Directory: t.TempDir(), ExtHooks: allowApprovalHook{}, Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
				if len(calls) == 0 {
					return provider.Turn{Text: "Done"}, nil
				}
				call := calls[0]
				calls = calls[1:]
				return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
			}}}})
			if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
				t.Fatal(err)
			}
			keys := setupDecisionKeys(t, f, "screen")
			task := decisionPeer(t, f, keys.Task.Token)
			watch := decisionPeer(t, f, keys.Task.Token)
			watch.attach(t, p.AttachParams{})
			var manager viewPeer
			if paired {
				q := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: ws})
				other := setupDecisionKeys(t, f, "unrelated")
				expectFault(t, attendancePeer(t, f), "session/initialize", decisionHello(p.PairingResponse(q.Challenge, ws, other.Management.Token)), p.CodeBiv, "")
				proof := p.PairingResponse(q.Challenge, ws, keys.Management.Token)
				manager = decisionPeer(t, f, proof)
				expectFault(t, attendancePeer(t, f), "session/initialize", decisionHello(proof), p.CodeBiv, "")
				expectFault(t, manager, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "never"}, p.CodeBiv, p.ErrRefused)
			}
			th := invoke[p.ThreadResult](t, task, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "thread", Attendance: p.Attended}).Thread
			id := invoke[p.TurnResult](t, task, "turn/start", p.TurnStartParams{Thread: th.ID, Text: "replace", RequestKey: "turn", Loop: p.LoopRequest{Version: 1}}).Turn.ID
			requests := 0
		watching:
			for {
				m := watch.recv(t)
				switch m.Method {
				case "turn/completed":
					break watching
				case "approval/requested":
					requests++
					var a p.ApprovalChanged
					if err := json.Unmarshal(m.Params, &a); err != nil {
						t.Fatal(err)
					}
					if !paired {
						verifyOriginal(t, path, "old")
						manager = reviewManager(t, matrixRun{id: core.RunID(id), fixture: f, keys: keys}, ws, a.Approval)
					}
					q := p.ApprovalDecideParams{ID: a.Approval.ID, RequestKey: "review", Revision: a.Approval.Revision, SHA256: a.Approval.SHA256, Decision: p.DecisionApprove}
					expectFault(t, task, "approval/decideProtected", q, p.CodeBiv, "")
					expectFault(t, task, "approval/decide", q, p.CodeBiv, "")
					expectFault(t, task, "question/answer", p.QuestionAnswerParams{ID: q.ID, Revision: q.Revision, SHA256: q.SHA256, RequestKey: "answer"}, p.CodeBiv, p.ErrNotFound)
					if _, err := e.DecideApproval(t.Context(), core.RunID(id), core.ApprovalDecision{RequestID: "http", ApprovalID: q.ID, RequestedSequence: q.Revision, SHA256: q.SHA256, Decision: "approve"}); !errors.Is(err, control.ErrForbidden) {
						t.Fatal(err)
					}
					bad := q
					bad.Revision++
					expectFault(t, manager, "approval/decideProtected", bad, p.CodeBiv, p.ErrConflict)
					bad = q
					bad.SHA256 = strings.Repeat("0", 64)
					expectFault(t, manager, "approval/decideProtected", bad, p.CodeBiv, p.ErrConflict)
					if !paired {
						q.Decision = p.DecisionDeny
					}
					out := invoke[p.ApprovalResult](t, manager, "approval/decideProtected", q)
					if out.Approval.Decision == nil || *out.Approval.Decision != q.Decision {
						t.Fatal(out)
					}
					expectFault(t, manager, "approval/decideProtected", q, p.CodeBiv, p.ErrAlreadyDecided)
				}
			}
			r, events, _, err := e.Snapshot(core.RunID(id), 0)
			if err != nil || r.Attendance != p.Attended {
				t.Fatal(r.Attendance, err)
			}
			effects := 0
			for _, ev := range events {
				if ev.File != nil && ev.File.Outcome == "applied" {
					effects++
				}
			}
			got, err := os.ReadFile(path)
			want := "old"
			n := 0
			if paired {
				want = "new"
				n = 1
			}
			if err != nil || string(got) != want || effects != n || requests != 1 {
				t.Fatalf("bytes=%q effects=%d approvals=%d err=%v", got, effects, requests, err)
			}
		})
	}
}
