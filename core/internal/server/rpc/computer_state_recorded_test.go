package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/protocolschema"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

type recordingHelper struct{ *desktop.Listener }

func (h recordingHelper) Ensure(ctx context.Context) (*desktop.Client, error) { return h.Client(ctx) }

func connectRecordingHelper(t *testing.T, ctx context.Context, l *desktop.Listener, dir string) {
	t.Helper()
	connectFixtureHelper(t, ctx, l, dir, nil)
}

func connectFixtureHelper(t *testing.T, ctx context.Context, l *desktop.Listener, dir string, reply func(p.Message) (json.RawMessage, bool)) {
	t.Helper()
	wait, stop := l.Await()
	defer stop()
	token, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(dir, "helper.sock"))
	if err != nil {
		t.Fatal(err)
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
	body, err := json.Marshal(desktop.Hello{Token: string(token), Version: desktop.Version,
		Permissions: desktop.Permissions{Accessibility: true, ScreenRecording: true}, Hosts: []desktop.App{{BundleID: "example.host", Name: "Host"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(p.Message{JSONRPC: "2.0", ID: "hello", Method: desktop.HelloMethod, Params: body}); err != nil {
		t.Fatal(err)
	}
	var hello p.Message
	if err := dec.Decode(&hello); err != nil || hello.Error != nil || hello.ID != "hello" {
		t.Fatal("helper handshake failed", err, hello.Error)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var req p.Message
			if dec.Decode(&req) != nil {
				return
			}
			out := json.RawMessage(`{}`)
			var handled bool
			if reply != nil {
				out, handled = reply(req)
			}
			if !handled {
				out = json.RawMessage(`{}`)
				switch req.Method {
				case desktop.ListMethod:
					out = json.RawMessage(`{"apps":[]}`)
				case desktop.TaskBeginMethod, desktop.TaskEndMethod:
				default:
					t.Errorf("unexpected real helper request: %s", req.Method)
					conn.Close()
					return
				}
			}
			if enc.Encode(p.Message{JSONRPC: "2.0", ID: req.ID, Result: out}) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { conn.Close(); <-done })
	if _, err := wait(ctx); err != nil {
		t.Fatal(err)
	}
}

type computerScreen struct {
	viewPeer
	trace bytes.Buffer
	queue []p.Message
}

func (s *computerScreen) record(t *testing.T, dir, method, kind string, m p.Message) {
	t.Helper()
	raw := m.Params
	if kind == "result" {
		raw = m.Result
	}
	if err := protocolschema.Validate(method, kind, raw); err != nil {
		t.Fatal(method, err)
	}
	m.JSONRPC = "2.0"
	if err := json.NewEncoder(&s.trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
		t.Fatal(err)
	}
}

func (s *computerScreen) call(t *testing.T, id, method string, params, out any) {
	t.Helper()
	s.send(t, id, method, params)
	if q, ok := params.(p.InitializeParams); ok {
		q.Credential = "test-credential"
		params = q
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	s.record(t, "to_engine", method, "params", p.Message{ID: id, Method: method, Params: raw})
	for {
		m := s.recv(t)
		if m.Method != "" {
			s.queue = append(s.queue, m)
			continue
		}
		if m.ID != id || m.Error != nil {
			t.Fatal(method, m.Error)
		}
		if err := json.Unmarshal(m.Result, out); err != nil {
			t.Fatal(err)
		}
		s.record(t, "to_screen", method, "result", m)
		return
	}
}

func (s *computerScreen) next(t *testing.T) p.Message {
	t.Helper()
	var m p.Message
	if len(s.queue) > 0 {
		m, s.queue = s.queue[0], s.queue[1:]
	} else {
		m = s.recv(t)
	}
	s.record(t, "to_screen", m.Method, "params", m)
	return m
}

func (s *computerScreen) change(t *testing.T, available, active, paused bool) {
	t.Helper()
	m := s.next(t)
	var ch p.ComputerChanged
	if m.Method != "computer/updated" || json.Unmarshal(m.Params, &ch) != nil ||
		ch.Computer.Available != available || ch.Computer.Active != active || ch.Computer.Paused != paused {
		t.Fatalf("unexpected computer state: %s %s", m.Method, m.Params)
	}
}

func TestRecordedComputerState(t *testing.T) {
	t.Setenv("TMPDIR", "/private/tmp")
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	helperDir := filepath.Join(dir, "helper")
	listener, err := desktop.Listen(helperDir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	rounds := make(chan struct{}, 1)
	continueAct := make(chan struct{})
	round := 0
	model := viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
		round++
		switch round {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "apps", Name: "computer_apps", Arguments: []byte(`{}`)}}}, nil
		case 2:
			rounds <- struct{}{}
			select {
			case <-continueAct:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "press", Name: "computer_act", Arguments: []byte(`{"app":"example.notes","action":"press","ref":"b1"}`)}}}, nil
		default:
			return provider.Turn{Text: "Done."}, nil
		}
	}}
	feed := new(core.CommitFeed)
	engine, err := activefixture.New(t, ctx, core.Config{Directory: dir, Helper: recordingHelper{listener},
		Commits: []*core.CommitFeed{feed}, Credentials: viewCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); engine.Close() }()
	if _, err := engine.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	f := newScreens(t)
	owner, err := f.server.store.Authenticate(f.token)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := f.server.store.SetupClient(owner, "recording")
	if err != nil {
		t.Fatal(err)
	}
	v := newView(f.server.incarnation, nil)
	project := consumer{v: v, source: engine, lang: present.English, itemKind: core.ToolItemKindLookup(engine),
		cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	for method, handler := range map[string]Handler{"session/attach": v.attach, "blob/read": v.readBlob} {
		if err := f.server.Register(method, handler); err != nil {
			t.Fatal(err)
		}
	}
	threads := service.NewThreads(engine, present.English)
	threads.Policy = nil
	if err := RegisterThreads(f.server, v, threads); err != nil {
		t.Fatal(err)
	}
	ctl := core.ComputerController(engine)
	listener.BindController(ctl)
	if err := RegisterComputer(f.server, v, ctl, dir); err != nil {
		t.Fatal(err)
	}
	left, right := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); f.server.connection(ctx, right) }()
	defer func() { left.Close(); <-done }()
	deadline, _ := ctx.Deadline()
	if err := left.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	s := computerScreen{viewPeer: viewPeer{left, bufio.NewReader(left), done}}
	s.trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	var hello p.InitializeResult
	s.call(t, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Client: p.ClientInfo{Name: "Biv", Version: "1"},
		Features: p.Features, Credential: issued.Task.Token}, &hello)
	var cut p.AttachResult
	s.call(t, "cut", "session/attach", p.AttachParams{}, &cut)
	var status p.ComputerResult
	s.call(t, "status", "computer/status", p.Empty{}, &status)
	if cut.Snapshot == nil || cut.Snapshot.Computer == nil || *cut.Snapshot.Computer != status.Computer || status.Computer.Available {
		t.Fatal("initial snapshot differs from live status")
	}
	connectRecordingHelper(t, ctx, listener, helperDir)
	s.change(t, true, false, false)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var thread p.ThreadResult
	s.call(t, "thread", "thread/start", p.ThreadStartParams{RequestKey: "thread", Workspace: ws}, &thread)
	if s.next(t).Method != "thread/updated" {
		t.Fatal("missing thread reservation")
	}
	start := func(id, text string) p.TurnID {
		var result p.TurnResult
		s.call(t, id, "turn/start", p.TurnStartParams{Thread: thread.Thread.ID, RequestKey: id, Text: text, Loop: p.LoopRequest{Version: 1, Reads: 2}}, &result)
		return result.Turn.ID
	}
	drain := func() {
		t.Helper()
		before := v.head
		marks, _ := feed.Drain()
		if err := project.consume(ctx, marks, true); err != nil {
			t.Fatal(err)
		}
		for seq := before + 1; seq <= v.head; seq++ {
			if got := changeSeq(t, s.next(t)); got != seq {
				t.Fatalf("seq %d, want %d", got, seq)
			}
		}
	}
	waitTurn := func(id p.TurnID) {
		t.Helper()
		for {
			run, changed, err := engine.Status(core.RunID(id))
			if err != nil {
				t.Fatal(err)
			}
			if run.State != core.Running {
				if run.State != core.Completed {
					t.Fatal(run.State, run.Error)
				}
				return
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	first := start("first", "List the apps.")
	select {
	case <-rounds:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	s.change(t, true, true, false)
	drain()
	q := p.ComputerPauseParams{RequestKey: "stop", Paused: true}
	s.call(t, "pause", "computer/pause", q, &status)
	s.change(t, true, false, true)
	close(continueAct)
	waitTurn(first)
	s.change(t, false, false, true)
	drain()
	if !strings.Contains(s.trace.String(), `"tool":"computer_act","output":"\nTool error: You stopped Biv. It will continue after your next message."`) {
		t.Fatal("the attempted action did not report the stop latch")
	}
	second := start("second", "Continue.")
	waitTurn(second)
	s.change(t, false, false, false)
	drain()
	var replay p.ComputerResult
	s.call(t, "retry", "computer/pause", q, &replay)
	if replay != status || !replay.Computer.Paused {
		t.Fatal("pause retry lost its receipt")
	}
	s.call(t, "current", "computer/status", p.Empty{}, &status)
	if status.Computer.Paused || status.Computer.Active {
		t.Fatal("old request key stopped the next turn")
	}
	s.trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	data := strings.NewReplacer(ws, "/work/computer", string(thread.Thread.ID), "computer-thread", string(first), "computer-first", string(second), "computer-second").Replace(s.trace.String())
	stamps := regexp.MustCompile(`("(?:created_at|updated_at|started_at|ended_at)":")[^"]+"`)
	data = stamps.ReplaceAllString(data, `${1}2026-11-28T00:00:00Z"`)
	const path = "../../../protocol/testdata/flows/computer-state.jsonl"
	if os.Getenv("BIV_COMPUTER_STATE_RECORDING_UPDATE") == "1" {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != data {
		t.Fatal("computer-state recording differs", err)
	}
	s.send(t, "unpause", "computer/pause", p.ComputerPauseParams{RequestKey: "continue", Paused: false})
	if fault := s.recv(t).Error; fault == nil || fault.Code != p.CodeInvalidParams {
		t.Fatal("explicit unpause must be invalid params", fault)
	}
}
