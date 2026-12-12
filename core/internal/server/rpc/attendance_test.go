package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type attendanceVault struct{ access.Vault }

func (attendanceVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	return name == provider.OpenAI && mode == provider.OAuth, nil
}

func (attendanceVault) Load(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return viewCredentials{}.Get(ctx, name, mode)
}

func (v *attendanceVault) Probe(_ context.Context, name provider.Name, mode provider.AuthMode) credentials.ProbeResult {
	if ok, _ := v.Configured(name, mode); ok {
		return credentials.ProbeResult{State: credentials.ProbeUsable}
	}
	return credentials.ProbeResult{State: credentials.ProbeAbsent}
}

func attendanceCredentials(t *testing.T) *access.Manager {
	t.Helper()
	m := access.New(&attendanceVault{}, nil)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := m.Status(t.Context(), provider.OpenAI, provider.OAuth); err != nil {
		t.Fatal(err)
	}
	return m
}

func attendanceClient(t *testing.T, f screenFixture, name string, grants ...string) control.Issued {
	t.Helper()
	operator, err := f.server.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	client, err := f.server.store.Register(operator, control.Registration{RequestID: name, ClientName: name,
		Workspaces: []string{"/"}, Grants: grants, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func initializedAttendancePeer(t *testing.T, f screenFixture, token string) viewPeer {
	t.Helper()
	peer := attendancePeer(t, f)
	hello := invoke[p.InitializeResult](t, peer, "session/initialize", p.InitializeParams{
		Protocol: p.Version, Credential: token, Features: p.Features})
	if len(hello.Features) != 0 || hello.Incarnation != f.server.incarnation {
		t.Fatalf("unexpected initialization: %+v", hello)
	}
	return peer
}

func attendancePeer(t *testing.T, f screenFixture) viewPeer {
	t.Helper()
	left, right := net.Pipe()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); f.server.connection(ctx, right) }()
	t.Cleanup(func() { stop(); left.Close(); <-done })
	deadline, _ := ctx.Deadline()
	if err := left.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return viewPeer{left, bufio.NewReader(left), done}
}

func TestAttendanceAdmission(t *testing.T) {
	dir := t.TempDir()
	f, engine, threads := durableScreen(t, newScreens(t), core.Config{Directory: dir, Credentials: attendanceCredentials(t),
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			return provider.Turn{Text: "Done."}, nil
		}}}})
	{
		{
			if _, err := engine.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
				t.Fatal(err)
			}
			operator, err := f.server.store.Authenticate(f.token)
			if err != nil {
				t.Fatal(err)
			}
			client, err := f.server.store.Register(operator, control.Registration{RequestID: "biv", ClientName: "biv",
				Workspaces: []string{"/"}, Grants: []string{"submit", "read"}, ExpiresAt: time.Now().Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			peer := initializedAttendancePeer(t, f, client.Token)
			ws, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			start := p.ThreadStartParams{RequestKey: "thread", Workspace: ws, Attendance: p.Unattended}
			turn := p.TurnStartParams{RequestKey: "turn", Text: "Hello.", Attendance: p.Unattended}
			thread := invoke[p.ThreadResult](t, peer, "thread/start", start).Thread
			turn.Thread = thread.ID
			if !slices.Equal(threads.ReservedThreads(), []p.Thread{thread}) {
				t.Fatalf("reservations=%v", threads.ReservedThreads())
			}
			result := invoke[p.TurnResult](t, peer, "turn/start", turn)
			run := waitTurn(t, engine, result.Turn.ID)
			r := run.Request
			if run.State != core.Completed || run.Attendance != p.Unattended || run.SessionID != core.SessionID(thread.ID) || len(engine.List()) != 1 ||
				r.ClientID != client.Client.ID || r.OwnerInput != nil || r.AllowWrite || r.AllowExec || r.IdentityDefault != "" {
				t.Fatalf("state=%s attendance=%s thread=%s client=%s owner input=%t write=%t exec=%t identity=%q",
					run.State, run.Attendance, run.SessionID, r.ClientID, r.OwnerInput != nil, r.AllowWrite, r.AllowExec, r.IdentityDefault)
			}
		}
	}
}

func TestRecordedGateAttendance(t *testing.T) {
	f := threadEngine(t, viewModel{})
	s := computerScreen{viewPeer: attendancePeer(t, f.screenFixture)}
	s.trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	var hello p.InitializeResult
	client := attendanceClient(t, f.screenFixture, "recorder", "submit", "read")
	s.call(t, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: client.Token,
		Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features}, &hello)
	s.call(t, "cut", "session/attach", p.AttachParams{}, new(p.AttachResult))
	var th p.ThreadResult
	s.call(t, "new", "thread/start", p.ThreadStartParams{RequestKey: "reserve", Workspace: f.workspace, Attendance: p.Unattended}, &th)
	m := s.next(t)
	var updated p.ThreadUpdated
	if m.Method != "thread/updated" || json.Unmarshal(m.Params, &updated) != nil || updated.Thread != th.Thread {
		t.Fatalf("unexpected reservation update: %+v", m)
	}
	s.trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	data := strings.NewReplacer(f.workspace, "/work/guide", string(th.Thread.ID), "gate-thread",
		th.Thread.CreatedAt.Format(time.RFC3339Nano), "2026-12-03T00:00:00Z").Replace(s.trace.String())
	const path = "../../../protocol/testdata/flows/gate-attendance.jsonl"
	if os.Getenv("BIV_GATE_RECORDINGS_UPDATE") == "1" {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != data {
		t.Fatalf("gate-attendance recording differs: %v", err)
	}
}

func TestAttendanceNegotiatedBoundAndInherited(t *testing.T) {
	auth := newScreens(t)
	client := attendanceClient(t, auth, "task", "submit", "read", "control")
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := core.Config{Directory: dir, Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			return provider.Turn{Text: "ok"}, nil
		}},
	}}
	var empty, consumed p.ThreadID
	start := p.ThreadStartParams{Workspace: ws, RequestKey: "bound", Attendance: p.Unattended}
	q := p.TurnStartParams{Text: "hello", RequestKey: "turn"}
	if !t.Run("bindings", func(t *testing.T) {
		f, e, threads := durableScreen(t, auth, cfg)
		if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
			t.Fatal(err)
		}
		peer := initializedAttendancePeer(t, f, client.Token)
		other := initializedAttendancePeer(t, f, client.Token)
		operator := initializedAttendancePeer(t, f, auth.token)
		expectFault(t, operator, "thread/start", start, p.CodeBiv, p.ErrRefused)
		consumed = invoke[p.ThreadResult](t, peer, "thread/start", start).Thread.ID
		unused := start
		unused.RequestKey = "empty"
		empty = invoke[p.ThreadResult](t, peer, "thread/start", unused).Thread.ID
		q.Thread = consumed
		expectFault(t, other, "turn/start", q, p.CodeBiv, p.ErrRefused)
		expectFault(t, other, "thread/start", start, p.CodeBiv, p.ErrRefused)
		q.Attendance = p.Attended
		expectFault(t, peer, "turn/start", q, p.CodeBiv, p.ErrRefused)
		if len(threads.ReservedThreads()) != 2 || len(e.List()) != 0 {
			t.Fatal("a refusal consumed a reservation")
		}
		q.Attendance = ""
		id := invoke[p.TurnResult](t, peer, "turn/start", q).Turn.ID
		run := waitTurn(t, e, id)
		if run.State != core.Completed || run.Attendance != p.Unattended || run.Request.ClientID != client.Client.ID {
			t.Fatalf("root: %s %s %s", run.State, run.Attendance, run.Request.ClientID)
		}
		expectFault(t, other, "turn/start", q, p.CodeBiv, p.ErrRefused)
		expectFault(t, other, "thread/start", start, p.CodeBiv, p.ErrRefused)
		for _, kind := range []p.Attendance{p.Attended, ""} {
			s := p.ThreadStartParams{Workspace: ws, RequestKey: "ordinary-" + string(kind), Attendance: kind}
			th := invoke[p.ThreadResult](t, peer, "thread/start", s).Thread.ID
			turn := p.TurnStartParams{Thread: th, RequestKey: s.RequestKey, Text: "ok"}
			if kind == "" {
				turn.Attendance = p.Unattended
				expectFault(t, peer, "turn/start", turn, p.CodeBiv, p.ErrRefused)
				turn.Attendance = ""
			}
			current := waitTurn(t, e, invoke[p.TurnResult](t, peer, "turn/start", turn).Turn.ID)
			req := current.Request
			if current.State != core.Completed || current.Attendance != kind || req.OwnerInput != nil ||
				req.IdentityDefault != "" || req.AllowExec || req.AllowWrite || req.AllowMemoryWrite {
				t.Fatalf("unexpected grants or authority: %s %q", current.ID, current.Attendance)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "runs", string(current.ID)+".jsonl"))
			if err != nil || bytes.Contains(raw, []byte(client.Token)) ||
				bytes.Contains(raw, []byte(`"attendance":`)) != (kind != "") || bytes.Contains(raw, []byte(`"owner":{`)) {
				t.Fatalf("unexpected journal attribution for %s: %v", th, err)
			}
		}
		reply := func(method string, params any) p.Message {
			peer.send(t, "view-call", method, params)
			for {
				m := peer.recv(t)
				if m.Kind() != p.KindNotification {
					if m.ID != "view-call" {
						t.Fatalf("unexpected response ID %q", m.ID)
					}
					return m
				}
			}
		}
		for range 2 {
			if m := reply("session/attach", p.AttachParams{}); m.Error != nil {
				t.Fatal(m.Error)
			}
		}
		if m := reply("turn/start", q); m.Error == nil || m.Error.Data == nil || m.Error.Data.Kind != p.ErrRefused {
			t.Fatalf("view replacement: %+v", m.Error)
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-peer.done:
		case <-time.After(5 * time.Second):
			t.Fatal("connection did not retire")
		}
		q.Thread = empty
		expectFault(t, other, "turn/start", q, p.CodeBiv, p.ErrRefused)
	}) {
		return
	}
	t.Run("restart", func(t *testing.T) {
		f, e, threads := durableScreen(t, auth, cfg)
		f.server.incarnation = "second"
		peer := initializedAttendancePeer(t, f, client.Token)
		for _, id := range []p.ThreadID{consumed, empty} {
			q.Thread, q.RequestKey = id, "after-restart"
			expectFault(t, peer, "turn/start", q, p.CodeBiv, p.ErrRefused)
		}
		expectFault(t, peer, "thread/start", start, p.CodeBiv, p.ErrRefused)
		pending := threads.ReservedThreads()
		if len(pending) != 1 || pending[0].ID != empty || len(e.List()) != 3 {
			t.Fatalf("pending=%v runs=%d", pending, len(e.List()))
		}
	})
	t.Run("child-and-extension", testAttendanceExecution)
}

type attendanceExtension struct {
	offer chan extport.Scope
}

func (e attendanceExtension) Offer(_ context.Context, s extport.Scope, _ string) ([]extport.Tool, string, error) {
	e.offer <- s
	return nil, "trusted-fixture", nil
}

func (attendanceExtension) Call(context.Context, extport.Scope, extport.Tool, provider.ToolCall) (string, error) {
	return "", errors.New("unexpected extension call")
}

func (attendanceExtension) ResolveHooks(context.Context, string, extport.Scope) ([]hooks.Hook, error) {
	return []hooks.Hook{{Event: hooks.PreToolUse, Origin: hooks.User,
		Command: `printf '%s' '{"decision":"ask"}'`, Timeout: time.Second}}, nil
}

func testAttendanceExecution(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ext := attendanceExtension{offer: make(chan extport.Scope, 1)}
	var rounds atomic.Int32
	parentReady, probe := make(chan struct{}), make(chan struct{})
	f := engineViewConfig(t, viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
		if rounds.Add(1) == 1 {
			close(parentReady)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		select {
		case <-probe:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: []byte(`{"path":"fixture"}`)}}}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}, core.Config{Directory: t.TempDir(), ExtTools: ext, ExtHooks: ext})
	client := attendanceClient(t, f.screenFixture, "parent", "submit", "read", "control", "write")
	who, err := f.server.store.Authenticate(client.Token)
	if err != nil {
		t.Fatal(err)
	}
	m := core.MutationRecord{Key: "parent", Digest: "parent", Reservation: &core.ReservationOrigin{
		Session: "unattended-fixture", CreatedAt: time.Now().UTC(), Key: "reservation", Digest: "reservation"}}
	req, err := core.ParseRequest(core.Request{RequestID: m.Key, Workspace: f.workspace, ClientID: client.Client.ID,
		Mode: "work", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: "task",
		MaxTasks: 1, MaxTurns: 4, Loop: p.LoopRequest{Version: 1}, Unattended: true,
		ApprovalPolicy: "guarded", AllowWrite: true})
	if err != nil {
		t.Fatal(err)
	}
	root, err := f.engine.SubmitWithWorkAccess(core.WithMutation(ctx, m, who.Commit), req, core.WorkAccess{Commit: who.Commit})
	if err != nil {
		t.Fatal(err)
	}
	defer f.engine.Cancel(root.ID)
	select {
	case s := <-ext.offer:
		if !s.Unattended || s.Write {
			t.Fatalf("trusted extension: unattended=%t manage=%t", s.Unattended, s.Write)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-parentReady:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := f.engine.Delegate(ctx, root.ID, core.TaskRequest{RequestID: "memory", Prompt: "read", MaxTurns: 1,
		AllowMemoryWrite: true}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("personal mutation grant: %v", err)
	}
	child, err := f.engine.Delegate(ctx, root.ID, core.TaskRequest{RequestID: "child", Prompt: "read", MaxTurns: 1})
	if err != nil {
		t.Fatal(err)
	}
	r := child.Request
	if child.RootRunID != root.ID || child.Attendance != p.Unattended || r.Loop.Version != 0 || r.Unattended ||
		r.AgentClient || r.OwnerInput != nil || r.IdentityDefault != "" || r.AllowMemoryWrite {
		t.Fatalf("child root=%s attendance=%q flags=%t/%t/%t", child.RootRunID, child.Attendance, r.Unattended, r.AgentClient, r.AllowMemoryWrite)
	}
	in := core.Instruction{RequestID: "steer", Text: "test", OwnerInput: &core.OwnerInput{}}
	if _, err := f.engine.Steer(ctx, child.ID, in); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("marked steer: %v", err)
	}
	in.OwnerInput = nil
	receipt, err := f.engine.Steer(ctx, child.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	_, event, err := f.engine.Event(child.ID, receipt.Sequence)
	if err != nil || event.Instruction == nil || event.Instruction.OwnerInput != nil || event.Owner != nil {
		t.Fatalf("unexpected steer attribution: %v", err)
	}
	close(probe)
	var cursor uint64
	for {
		run, batch, changed, err := f.engine.EventBatch(child.ID, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range batch {
			cursor = ev.Sequence
			if ev.Approval != nil || ev.Owner != nil {
				t.Fatalf("unexpected child event: %s", ev.Kind)
			}
			if ev.Message != nil && ev.Message.ToolCallID == "read" {
				var result struct{ Refused, Class string }
				if !ev.Message.IsError || json.Unmarshal([]byte(ev.Message.Content), &result) != nil ||
					result.Refused != "needs_owner" || result.Class != "hook_ask" {
					t.Fatalf("child gate: %+v", result)
				}
				return
			}
		}
		if cursor < run.Sequence {
			continue
		}
		if run.State != core.Running {
			t.Fatalf("child ended without refusal: %s", run.State)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
