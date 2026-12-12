package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

type admitHelper struct {
	clients chan *Client
	ensures atomic.Int32
}

func admitted(clients ...*Client) *admitHelper {
	h := &admitHelper{clients: make(chan *Client, 4)}
	for _, c := range clients {
		h.clients <- c
	}
	return h
}

func (h *admitHelper) Ensure(ctx context.Context) (*Client, error) {
	h.ensures.Add(1)
	select {
	case c := <-h.clients:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestIdlePauseSurvivesRestartUntilUserMessage(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "helper"), 0700))
	var before, after Controller
	var cut State
	publish := func(s State) error { cut = s; return nil }
	must(t, before.Observe(dir, publish))
	stopped, err := before.Pause()
	must(t, err)
	if !stopped.Paused {
		t.Fatal("idle pause did not latch")
	}
	cut = State{}
	must(t, after.Observe(dir, publish))
	if !cut.Paused {
		t.Fatal("initial snapshot lost the persisted pause")
	}
	must(t, after.UserMessage(dir, "next"))
	if cut.Paused {
		t.Fatal("idle stop was not cleared by the next user message")
	}
}

func TestLiveStateAcrossHelperAndIdleTransitions(t *testing.T) {
	t.Setenv("TMPDIR", "/private/tmp")
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	helperDir := filepath.Join(dir, "helper")
	l, err := Listen(helperDir)
	must(t, err)
	defer l.Close()
	must(t, l.ListenStatus())
	var ctl Controller
	l.BindController(&ctl)
	events := make(chan State, 16)
	must(t, ctl.Observe(dir, func(s State) error { events <- s; return nil }))
	next := func(want State) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("missed %+v: %v", want, ctx.Err())
		}
	}
	next(State{})
	var f *fakeHelper
	c := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, helperDir) })
	note := func(method, params string) {
		t.Helper()
		b, err := protocol.Encode(protocol.Message{Method: method, Params: json.RawMessage(params)})
		must(t, err)
		_, err = f.conn.Write(b)
		must(t, err)
	}
	note(PermissionsChanged, `{"accessibility":true,"screen_recording":true}`)
	next(State{Available: true})
	turn := ctl.Turn(admitted(c), dir, "thread")
	reply := func(method string, op func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- op() }()
		m, err := readMessage(f.r)
		must(t, err)
		if m.Method != method {
			t.Fatalf("got helper method %q, want %q", m.Method, method)
		}
		data, err := protocol.Encode(protocol.Message{ID: m.ID, Result: json.RawMessage(`{}`)})
		must(t, err)
		_, err = f.conn.Write(data)
		must(t, err)
		select {
		case err := <-done:
			must(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	begin := func() error { _, err := turn.Client(ctx, true); return err }
	reply(TaskBeginMethod, begin)
	next(State{Available: true, Active: true})
	app := App{Name: "Paper", BundleID: "example.paper"}
	must(t, turn.SetApp(l.Current(), app))
	next(State{Available: true, Active: true, App: app})
	ended := l.Current()
	reply(TaskEndMethod, func() error { return turn.End(ctx) })
	next(State{Available: true})
	next(State{})
	must(t, turn.SetApp(ended, app))

	c = admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, helperDir) })
	note(PermissionsChanged, `{"accessibility":true,"screen_recording":true}`)
	next(State{Available: true})
	turn = ctl.Turn(admitted(c), dir, "thread")
	reply(TaskBeginMethod, begin)
	next(State{Available: true, Active: true})
	note(Stopped, `{}`)
	next(State{Available: true, Paused: true})
	must(t, ctl.UserMessage(dir, "other thread"))
	if turn.CheckAct() == nil {
		t.Fatal("another thread cleared the helper's stop")
	}
	reply(TaskEndMethod, func() error { return turn.End(ctx) })
	next(State{Paused: true})
	must(t, Resume(helperDir))
	_, err = ReportedPermissions(ctx, helperDir)
	must(t, err)
	next(State{})
	admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, helperDir) })
	note(PermissionsChanged, `{"accessibility":true,"screen_recording":true}`)
	next(State{Available: true})
	note(PermissionsChanged, `{"accessibility":false,"screen_recording":true}`)
	next(State{})
	note(PermissionsChanged, `{"accessibility":true,"screen_recording":true}`)
	next(State{Available: true})
	must(t, f.conn.Close())
	next(State{})
}
