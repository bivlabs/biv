package conn

import (
	"bufio"
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func (e peer) initialize(t *testing.T, incarnation string) {
	t.Helper()
	m := e.read(t)
	if m.Method != "session/initialize" {
		t.Fatalf("first request: %s", m.Method)
	}
	e.send(t, p.Message{ID: m.ID, Result: raw(t, p.InitializeResult{Protocol: Version, Incarnation: incarnation, Features: p.Features})})
}

func TestOneShotLossBetweenCallsEndsConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	left, right := net.Pipe()
	wire := newWire(ctx, left)
	retried := false
	c := &Client{cfg: Config{NoReconnect: true, Wait: func(context.Context, time.Duration) error {
		retried = true
		return ErrDisconnected
	}}, current: wire, events: make(chan Event, 1), done: make(chan struct{})}
	go c.run(ctx, wire, nil, p.AttachParams{})
	right.Close()
	select {
	case <-c.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := c.socket(); !errors.Is(err, ErrDisconnected) || retried {
		t.Fatal(err, retried)
	}
}

func TestInterruptedReplayUsesDeliveredCursorAndDoesNotRetryMutation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		first, a := net.Pipe()
		second, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		var attempts int
		delays := make(chan time.Duration, 8)
		cfg := Config{Socket: filepath.Join(t.TempDir(), "core-rpc.sock"), Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			attempts++
			switch attempts {
			case 1:
				return first, nil
			case 8:
				return second, nil
			default:
				return nil, ErrDisconnected
			}
		}, Wait: func(ctx context.Context, d time.Duration) error {
			select {
			case delays <- d:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		path := credential(t, cfg.Socket, "task-token")
		saved := p.AttachParams{Incarnation: "old", After: new(uint64(11))}
		opened := make(chan opening, 1)
		go func() { c, err := Open(ctx, cfg, path, saved); opened <- opening{c, err} }()
		e := peer{a, bufio.NewReader(a)}
		e.initialize(t, "old")
		m := e.read(t)
		equalJSON(t, m.Params, raw(t, saved))
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.AttachResult{Mode: p.AttachReplay, From: 11, Seq: 100, Incarnation: "old"})})
		r := take(t, ctx, opened)
		if r.err != nil {
			t.Fatal(r.err)
		}
		c := r.c
		defer c.Close()
		if take(t, ctx, c.Events()).Attach.Mode != p.AttachReplay {
			t.Fatal("expected replay")
		}
		e.send(t, p.Message{Method: "request/progress", Params: raw(t, p.ProgressParams{Change: p.Change{Seq: 12}})})
		if take(t, ctx, c.Events()).Notification == nil {
			t.Fatal("missing first replay frame")
		}
		result := make(chan error, 1)
		go func() {
			_, err := c.StartTurn(ctx, p.TurnStartParams{RequestKey: "once", Thread: "thread", Text: "hello", Loop: p.LoopRequest{Version: 1, Reads: 4}})
			result <- err
		}()
		m = e.read(t)
		if m.Method != "turn/start" {
			t.Fatalf("unexpected %s", m.Method)
		}
		equalJSON(t, m.Params, []byte(`{"thread":"thread","text":"hello","request_key":"once"}`))
		a.Close()
		if !errors.Is(take(t, ctx, result), ErrDisconnected) {
			t.Fatal("pending request survived disconnect")
		}
		if take(t, ctx, c.Events()).Disconnected == nil {
			t.Fatal("missing reconnect transition")
		}
		if !take(t, ctx, c.Events()).Reconnecting {
			t.Fatal("missing backoff-to-dial transition")
		}
		e = peer{b, bufio.NewReader(b)}
		e.initialize(t, "new")
		m = e.read(t)
		if m.Method != "session/attach" {
			t.Fatalf("unexpected %s", m.Method)
		}
		equalJSON(t, m.Params, []byte(`{"after":12,"incarnation":"old"}`))
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.AttachResult{Mode: p.AttachSnapshot, Seq: 1, Incarnation: "new", Snapshot: &p.Snapshot{Provider: "second"}})})
		cut := take(t, ctx, c.Events()).Attach
		if cut == nil || cut.Seq != 1 || cut.Incarnation != "new" || cut.Snapshot.Provider != "second" || c.Initialized().Incarnation != "new" {
			t.Fatalf("restart did not install the new cut: %+v", cut)
		}
		for _, d := range []time.Duration{100, 200, 400, 800, 1600, 3000, 3000} {
			if got := take(t, ctx, delays); got != d*time.Millisecond {
				t.Fatalf("backoff: %v, want %dms", got, d)
			}
		}
		go func() {
			result <- c.SteerTurn(ctx, p.TurnSteerParams{Turn: "t", RequestKey: "next", Text: "pause here"})
		}()
		m = e.read(t)
		if m.Method != "turn/steer" {
			t.Fatalf("unexpected retried request: %s", m.Method)
		}
		equalJSON(t, m.Params, []byte(`{"turn":"t","request_key":"next","text":"pause here"}`))
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.Empty{})})
		if err := take(t, ctx, result); err != nil {
			t.Fatal(err)
		}
	})
}

func TestWorkingScreenRefusesAnotherVersionBeforeAttach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		client, server := net.Pipe()
		defer server.Close()
		cfg := Config{Socket: filepath.Join(t.TempDir(), "core-rpc.sock"), Dial: func(context.Context, string, string) (net.Conn, error) { return client, nil }}
		capability := credential(t, cfg.Socket, "task-token")
		result := make(chan error, 1)
		go func() {
			c, err := Open(ctx, cfg, capability, p.AttachParams{})
			if c != nil {
				c.Close()
			}
			result <- err
		}()
		e := peer{server, bufio.NewReader(server)}
		m := e.read(t)
		if m.Method != "session/initialize" {
			t.Fatalf("first request: %s", m.Method)
		}
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.InitializeResult{Protocol: "biv/2", Incarnation: "engine", Features: p.Features})})
		if err := take(t, ctx, result); err == nil {
			t.Fatal("accepted an engine of another protocol version")
		}
		if next, err := e.r.ReadBytes('\n'); err == nil || len(next) != 0 {
			t.Fatal("sent attach to an engine of another protocol version")
		}
	})
}
