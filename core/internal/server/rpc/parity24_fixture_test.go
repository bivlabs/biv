package rpc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type parityModel struct {
	provider.Backend
	mu     sync.Mutex
	rounds map[string][]provider.Input
	reply  func(context.Context, provider.Input, int) (provider.Turn, error)
}

func (*parityModel) HostsImageGeneration(a provider.AuthMode) bool { return a == provider.OAuth }

func (m *parityModel) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	m.mu.Lock()
	m.rounds[in.RunID] = append(m.rounds[in.RunID], in)
	n := len(m.rounds[in.RunID])
	m.mu.Unlock()
	if m.reply != nil {
		return m.reply(ctx, in, n)
	}
	return provider.Turn{Text: "42"}, nil
}

type parityService struct {
	screenFixture
	keys    control.SetupResult
	engine  *core.Engine
	threads *service.Threads
	model   *parityModel
	binding string
}

func parityServer(t *testing.T, cfg core.Config, model *parityModel) *parityService {
	t.Helper()
	model.rounds = make(map[string][]provider.Input)
	credentials := attendanceCredentials(t)
	status, err := credentials.Status(t.Context(), provider.OpenAI, provider.OAuth)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Directory, cfg.Credentials = t.TempDir(), credentials
	cfg.Backends = map[provider.Name]provider.Backend{provider.OpenAI: model}
	f, e, ops := durableServer(t, newScreens(t), cfg)
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	return &parityService{f, setupDecisionKeys(t, f, "parity"), e, ops, model, status.BindingID}
}

type paritySide struct {
	*parityService
	mode    p.Attendance
	ws      string
	peer    viewPeer
	manager viewPeer
	thread  p.ThreadID
}

func (s *parityService) side(t *testing.T, mode p.Attendance) paritySide {
	t.Helper()
	v := paritySide{parityService: s, mode: mode, ws: matrixDir(t), peer: attendancePeer(t, s.screenFixture)}
	if err := os.WriteFile(filepath.Join(v.ws, "seed"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke[p.InitializeResult](t, v.peer, "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: s.keys.Task.Token, Features: p.Features})
	if mode == p.Attended {
		q := invoke[p.ApprovalPairResult](t, v.peer, "approval/pair", p.ApprovalPairParams{Workspace: v.ws})
		v.manager = decisionPeer(t, s.screenFixture, p.PairingResponse(q.Challenge, v.ws, s.keys.Management.Token))
	}
	v.thread = invoke[p.ThreadResult](t, v.peer, "thread/start", p.ThreadStartParams{Workspace: v.ws, Attendance: mode, RequestKey: string(mode)}).Thread.ID
	return v
}

func (v paritySide) start(t *testing.T, key, prompt string) p.TurnID {
	t.Helper()
	q := p.TurnStartParams{Thread: v.thread, RequestKey: string(v.mode) + "-" + key, Text: prompt}
	if v.mode == p.Unattended {
		q.Attendance = p.Unattended
	} else {
		q.InputSource = p.InputTyped
	}
	return invoke[p.TurnResult](t, v.peer, "turn/start", q).Turn.ID
}

func (v paritySide) followup(t *testing.T, id p.TurnID) paritySide {
	t.Helper()
	if v.mode == p.Unattended {
		v.thread = invoke[p.ThreadResult](t, v.peer, "thread/fork", p.ThreadForkParams{Thread: v.thread, AfterTurn: id, Attendance: p.Unattended, RequestKey: "follow-" + string(id)}).Thread.ID
	}
	return v
}

type parityCut struct {
	core.Run
	events []core.Event
	inputs []provider.Input
}

func (v paritySide) cut(t *testing.T, id p.TurnID) parityCut {
	t.Helper()
	waitTurn(t, v.engine, id)
	r, ev, _, err := v.engine.Snapshot(core.RunID(id), 0)
	if err != nil || r.SessionID != core.SessionID(v.thread) || r.Attendance != v.mode || r.Request.Unattended != (v.mode == p.Unattended) || r.Request.Loop.Version != 1 {
		t.Fatalf("invalid cut: thread=%s state=%s attendance=%s err=%v", r.SessionID, r.State, r.Attendance, err)
	}
	v.model.mu.Lock()
	defer v.model.mu.Unlock()
	return parityCut{r, ev, slices.Clone(v.model.rounds[string(id)])}
}

func (v paritySide) receipt(t *testing.T, id p.TurnID) p.TurnReceipt {
	t.Helper()
	return invoke[p.TurnReceipt](t, v.peer, p.TurnReceiptMethod, p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve})
}

func parityCalls(steps ...provider.Turn) *parityModel {
	return &parityModel{reply: func(_ context.Context, _ provider.Input, n int) (provider.Turn, error) {
		if n <= len(steps) {
			return steps[n-1], nil
		}
		return provider.Turn{Text: "42"}, nil
	}}
}

func parityCall(name, args string) provider.Turn {
	return provider.Turn{ToolCalls: []provider.ToolCall{{ID: name, Name: name, Arguments: json.RawMessage(args)}}}
}

func parityBrief() provider.Turn {
	return parityCall("set_brief", `{"kind":"change","scale":"small_change","goal":"record","for_whom":"reader","done_when":["stored"],"files_estimate":1}`)
}

func (c parityCut) tool(t *testing.T, name string) provider.Message {
	t.Helper()
	for _, e := range c.events {
		if m := e.Message; m != nil && m.Role == provider.ToolRole && m.ToolCallID == name {
			return *m
		}
	}
	t.Fatalf("missing tool result %s (state %s)", name, c.State)
	return provider.Message{}
}
