package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

var waitGrants = Permissions{Accessibility: true, ScreenRecording: true}

func waitHello(t *testing.T, ctx context.Context, dir string, hello Hello) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn := dial(t, ctx, dir)
	token, err := os.ReadFile(filepath.Join(dir, "token"))
	must(t, err)
	hello.Token, hello.Version = string(token), Version
	params, err := json.Marshal(hello)
	must(t, err)
	line, err := protocol.Encode(protocol.Message{ID: "hello", Method: HelloMethod, Params: params})
	must(t, err)
	_, err = conn.Write(line)
	must(t, err)
	r := bufio.NewReader(conn)
	ack, err := readMessage(r)
	must(t, err)
	if ack.ID != "hello" || ack.Error != nil {
		t.Fatalf("hello not acknowledged: %+v", ack)
	}
	return conn, r
}

func waitServe(conn net.Conn, r *bufio.Reader, methods chan<- string) {
	for {
		m, err := readMessage(r)
		if err != nil {
			return
		}
		methods <- m.Method
		line, err := protocol.Encode(protocol.Message{ID: m.ID, Result: json.RawMessage(`{}`)})
		if err != nil {
			return
		}
		if _, err := conn.Write(line); err != nil {
			return
		}
	}
}

func waitMethod(t *testing.T, ctx context.Context, methods <-chan string, want string) {
	t.Helper()
	select {
	case got := <-methods:
		if got != want {
			t.Fatalf("program got %q, want %q", got, want)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestTurnBusyNeverWaits(t *testing.T) {
	ctx, dir, l := session(t)
	methods := make(chan string, 8)
	helper := admitted(admitProgram(t, ctx, l, func() {
		conn, r := waitHello(t, ctx, dir, Hello{Permissions: waitGrants, Hosts: []App{{BundleID: "example.term", Name: "Term"}}})
		go waitServe(conn, r, methods)
	}))
	var ctl Controller
	first, second := ctl.Turn(helper, dir, "one"), ctl.Turn(helper, dir, "two")
	var notices []string
	second.Notice = func(n protocol.ComputerNotice) error { notices = append(notices, n.Event); return nil }
	_, err := first.Client(ctx, false)
	must(t, err)
	waitMethod(t, ctx, methods, TaskBeginMethod)
	if _, err := second.Client(ctx, false); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatal(err)
	}
	if helper.ensures.Load() != 1 || len(notices) != 1 || notices[0] != "busy" {
		t.Fatalf("ensures %d, notices %v", helper.ensures.Load(), notices)
	}
	must(t, first.End(ctx))
}

func TestTurnEnsuresAgainAfterClose(t *testing.T) {
	ctx, dir, l := session(t)
	hello := Hello{Permissions: waitGrants, Hosts: []App{{BundleID: "example.term", Name: "Term"}}}
	before := make(chan string, 8)
	var gone net.Conn
	helper := admitted(admitProgram(t, ctx, l, func() {
		var r *bufio.Reader
		gone, r = waitHello(t, ctx, dir, hello)
		go waitServe(gone, r, before)
	}))
	var ctl Controller
	turn := ctl.Turn(helper, dir, "one")
	old, err := turn.Client(ctx, false)
	must(t, err)
	waitMethod(t, ctx, before, TaskBeginMethod)
	must(t, gone.Close())
	select {
	case <-old.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	after := make(chan string, 8)
	helper.clients <- admitProgram(t, ctx, l, func() {
		conn, r := waitHello(t, ctx, dir, hello)
		go waitServe(conn, r, after)
	})
	next, err := turn.Client(ctx, false)
	must(t, err)
	if next == old || helper.ensures.Load() != 2 {
		t.Fatalf("closed client reused: %t, ensures %d", next == old, helper.ensures.Load())
	}
	waitMethod(t, ctx, after, TaskBeginMethod)
	must(t, turn.End(ctx))
}

func TestTurnEndFreesTheSlot(t *testing.T) {
	ctx, dir, l := session(t)
	hello := Hello{Permissions: waitGrants, Hosts: []App{{BundleID: "example.term", Name: "Term"}}}
	methods := make(chan string, 8)
	c := admitProgram(t, ctx, l, func() {
		conn, r := waitHello(t, ctx, dir, hello)
		go waitServe(conn, r, methods)
	})
	var ctl Controller
	turn := ctl.Turn(admitted(c), dir, "one")
	held, err := turn.Client(ctx, false)
	must(t, err)
	waitMethod(t, ctx, methods, TaskBeginMethod)
	if _, err := bufio.NewReader(dial(t, ctx, dir)).ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("second program while held: %v", err)
	}
	must(t, turn.End(ctx))
	waitMethod(t, ctx, methods, TaskEndMethod)
	select {
	case <-held.Done():
	default:
		t.Fatal("the turn's end left its connection open")
	}
	next := admitProgram(t, ctx, l, func() { waitHello(t, ctx, dir, hello) })
	if next == held || len(next.Hosts()) != 1 || next.Hosts()[0] != hello.Hosts[0] {
		t.Fatalf("next program not admitted with its hosts: %+v", next.Hosts())
	}
}

type refusalHelper struct{ reason string }

func (r refusalHelper) Ensure(context.Context) (*Client, error) {
	return nil, Refusal{Reason: r.reason}
}

func TestEveryRefusalReasonRefuses(t *testing.T) {
	for _, reason := range []string{RefusedMultiplexer, RefusedRemoteLogin, RefusedStopKey, RefusedNoTerminal, "a_reason_from_later"} {
		t.Run(reason, func(t *testing.T) {
			ctx, dir, l := session(t)
			wait, _ := l.Await()
			_, r := waitHello(t, ctx, dir, Hello{Permissions: waitGrants, Hosts: []App{{BundleID: "example.term", Name: "Term"}}, Refused: reason})
			if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("refused program kept its connection: %v", err)
			}
			var refusal Refusal
			if _, err := wait(ctx); !errors.As(err, &refusal) || refusal.Reason != reason || l.Current() != nil {
				t.Fatal(err, l.Current())
			}
			var ctl Controller
			turn := ctl.Turn(refusalHelper{reason}, dir, "one")
			var notices []protocol.ComputerNotice
			turn.Notice = func(n protocol.ComputerNotice) error { notices = append(notices, n); return nil }
			if _, err := turn.Client(ctx, false); !errors.As(err, &refusal) {
				t.Fatal(err)
			}
			if len(notices) != 1 || notices[0] != (protocol.ComputerNotice{Event: "computer_refused", Subject: reason}) {
				t.Fatal(notices)
			}
			must(t, turn.End(ctx))
		})
	}
}

func TestListenerRefusalEndsOnlyEarlierWaits(t *testing.T) {
	ctx, dir, l := session(t)
	earlier, _ := l.Await()
	conn, r := waitHello(t, ctx, dir, Hello{Refused: RefusedMultiplexer})
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("refused program kept its connection: %v", err)
	}
	conn.Close()
	var refusal Refusal
	if _, err := earlier(ctx); !errors.As(err, &refusal) || refusal.Reason != RefusedMultiplexer {
		t.Fatal(err)
	}
	if l.Current() != nil {
		t.Fatal("a refused program was admitted")
	}
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if _, err := l.Client(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a refusal before the wait ended it: %v", err)
	}
}
