package supervise_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/supervise"
	"github.com/bivlabs/biv/core/protocol"
)

type fakePeer struct {
	wire [][]byte
	conn net.Conn
}

func newFakePeer(t *testing.T) *fakePeer {
	t.Helper()
	transcript, err := os.ReadFile("../testdata/contract/basic.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return &fakePeer{wire: bytes.Split(bytes.TrimSpace(transcript), []byte("\n"))}
}

func (f *fakePeer) dial(t *testing.T, ctx context.Context, dir string) {
	t.Helper()
	token, err := os.ReadFile(filepath.Join(dir, "helper", "token"))
	if err != nil {
		t.Fatal(err)
	}
	f.conn, err = new(net.Dialer).DialContext(ctx, "unix", filepath.Join(dir, "helper", "helper.sock"))
	if err != nil {
		t.Fatal(err)
	}
	conn := f.conn
	t.Cleanup(func() { conn.Close() })
	d, _ := ctx.Deadline()
	if err := f.conn.SetDeadline(d); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Write(append(bytes.ReplaceAll(f.wire[0], []byte("$TOKEN"), token), '\n')); err != nil {
		t.Fatal(err)
	}
	ack, err := bufio.NewReader(f.conn).ReadBytes('\n')
	if err != nil || !bytes.Equal(bytes.TrimSpace(ack), f.wire[1]) {
		t.Fatal("hello not acknowledged", err)
	}
}

func (f *fakePeer) notify(t *testing.T, ctx context.Context, c *desktop.Client, method string) {
	t.Helper()
	for _, line := range f.wire {
		if !bytes.Contains(line, []byte(`"method":"`+method+`"`)) {
			continue
		}
		if _, err := f.conn.Write(append(bytes.Clone(line), '\n')); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-c.Events():
			if ev.Method != method {
				t.Fatalf("got event %q, want %q", ev.Method, method)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return
	}
	t.Fatalf("no %q notification in transcript", method)
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "biv-i-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func TestSupervisorLifecycle(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := shortDir(t)
	s, err := supervise.Listen(dir)
	check(err)
	t.Cleanup(func() { check(s.Close()) })
	status := func(connection, ax, screen string) {
		t.Helper()
		var out bytes.Buffer
		check(cli.Run(ctx, []string{"--data-dir", dir, "computer", "status"}, cli.Streams{Out: &out, Err: io.Discard}))
		if out.String() != "Computer program: "+connection+"\nAccessibility: "+ax+"\nScreen Recording: "+screen+"\n" {
			t.Fatal(out.String())
		}
	}
	status("not connected", "not reported", "not reported")
	f := newFakePeer(t)
	c := ensureAnswered(t, ctx, s, supervise.Waits(s), func() { f.dial(t, ctx, dir) })
	status("connected", "granted", "not granted")
	f.notify(t, ctx, c, desktop.PermissionsChanged)
	status("connected", "granted", "granted")
	check(s.Close())
	if _, err := bufio.NewReader(f.conn).ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("peer at shutdown: %v", err)
	}
	for _, name := range []string{"helper.sock", "status.sock", "token"} {
		if _, err := os.Lstat(filepath.Join(dir, "helper", name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s at shutdown: %v", name, err)
		}
	}
	if _, err := s.Ensure(ctx); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("wait after shutdown: %v", err)
	}
	status("not connected", "not reported", "not reported")
}

func TestEnsureReplacesStoppedHelper(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := shortDir(t)
	s, err := supervise.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	waits := supervise.Waits(s)
	f := newFakePeer(t)
	first := ensureAnswered(t, ctx, s, waits, func() { f.dial(t, ctx, dir) })
	f.notify(t, ctx, first, desktop.Stopped)
	second := ensureAnswered(t, ctx, s, waits, func() {
		if _, err := bufio.NewReader(f.conn).ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("stopped connection kept: %v", err)
		}
		f.dial(t, ctx, dir)
	})
	if second == first || second.Stopped() {
		t.Fatalf("stopped client reused: %t", second == first)
	}
	f.notify(t, ctx, second, desktop.PermissionsChanged)
}

func ensureAnswered(t *testing.T, ctx context.Context, s *supervise.Supervisor, waits <-chan struct{}, connect func()) *desktop.Client {
	t.Helper()
	type result struct {
		c   *desktop.Client
		err error
	}
	got := make(chan result, 1)
	go func() { c, err := s.Ensure(ctx); got <- result{c, err} }()
	select {
	case <-waits:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	connect()
	r := <-got
	if r.err != nil {
		t.Fatal(r.err)
	}
	return r.c
}

type waitTurn struct {
	states  chan desktop.State
	notices chan protocol.ComputerNotice
}

func newWaitTurn(t *testing.T, s *supervise.Supervisor, dir string) (*desktop.Controller, *waitTurn) {
	t.Helper()
	w := &waitTurn{states: make(chan desktop.State, 16), notices: make(chan protocol.ComputerNotice, 16)}
	ctl := new(desktop.Controller)
	s.BindController(ctl)
	if err := ctl.Observe(dir, func(st desktop.State) error { w.states <- st; return nil }); err != nil {
		t.Fatal(err)
	}
	return ctl, w
}

func (w *waitTurn) turn(ctl *desktop.Controller, s *supervise.Supervisor, dir, thread string) *desktop.Turn {
	turn := ctl.Turn(s, dir, thread)
	turn.Notice = func(n protocol.ComputerNotice) error { w.notices <- n; return nil }
	return turn
}

func (w *waitTurn) state(t *testing.T, ctx context.Context) desktop.State {
	t.Helper()
	select {
	case st := <-w.states:
		return st
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return desktop.State{}
	}
}

func (w *waitTurn) notice(t *testing.T, ctx context.Context) protocol.ComputerNotice {
	t.Helper()
	select {
	case n := <-w.notices:
		return n
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return protocol.ComputerNotice{}
	}
}

func helloLine(t *testing.T, dir string, hello desktop.Hello) []byte {
	t.Helper()
	token, err := os.ReadFile(filepath.Join(dir, "helper", "token"))
	if err != nil {
		t.Fatal(err)
	}
	hello.Token, hello.Version = string(token), desktop.Version
	params, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	line, err := protocol.Encode(protocol.Message{ID: "hello", Method: desktop.HelloMethod, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func serveProgram(t *testing.T, ctx context.Context, dir string, hello desktop.Hello) net.Conn {
	t.Helper()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(dir, "helper", "helper.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := conn.Write(helloLine(t, dir, hello)); err != nil {
		t.Fatal(err)
	}
	go func() {
		dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
		for {
			var m protocol.Message
			if dec.Decode(&m) != nil {
				return
			}
			if m.Method == "" {
				continue
			}
			if enc.Encode(protocol.Message{JSONRPC: "2.0", ID: m.ID, Result: json.RawMessage(`{}`)}) != nil {
				return
			}
		}
	}()
	return conn
}

func TestEnsureWaitsForTheScreen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := shortDir(t)
	s, err := supervise.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctl, w := newWaitTurn(t, s, dir)
	if st := w.state(t, ctx); st != (desktop.State{}) {
		t.Fatal(st)
	}

	supervise.SetWait(s, 0)
	turn := w.turn(ctl, s, dir, "unanswered")
	for range 2 {
		if _, err := turn.Client(ctx, false); !errors.Is(err, desktop.ErrUnavailable) {
			t.Fatal(err)
		}
	}
	if st := w.state(t, ctx); st.Wanted != "unanswered" {
		t.Fatal(st)
	}
	if st := w.state(t, ctx); st != (desktop.State{}) {
		t.Fatal(st)
	}
	for _, want := range []string{"computer_waiting", "computer_unavailable"} {
		if n := w.notice(t, ctx); n.Event != want {
			t.Fatalf("notice %+v, want %s", n, want)
		}
	}
	if err := turn.End(ctx); err != nil {
		t.Fatal(err)
	}
	if len(w.states) != 0 || len(w.notices) != 0 {
		t.Fatal("a second wait in the same turn")
	}

	supervise.SetWait(s, time.Minute)
	turn = w.turn(ctl, s, dir, "refused")
	result := make(chan error, 1)
	go func() { _, err := turn.Client(ctx, false); result <- err }()
	if st := w.state(t, ctx); st.Wanted != "refused" {
		t.Fatal(st)
	}
	conn := serveProgram(t, ctx, dir, desktop.Hello{Refused: desktop.RefusedMultiplexer})
	var refusal desktop.Refusal
	if err := <-result; !errors.As(err, &refusal) || refusal.Reason != desktop.RefusedMultiplexer {
		t.Fatal(err)
	}
	if st := w.state(t, ctx); st != (desktop.State{}) {
		t.Fatal(st)
	}
	if w.notice(t, ctx).Event != "computer_waiting" {
		t.Fatal("no waiting notice")
	}
	if n := w.notice(t, ctx); n.Event != "computer_refused" || n.Subject != desktop.RefusedMultiplexer {
		t.Fatal(n)
	}
	if err := turn.End(ctx); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	turn = w.turn(ctl, s, dir, "answered")
	go func() { _, err := turn.Client(ctx, false); result <- err }()
	if st := w.state(t, ctx); st.Wanted != "answered" {
		t.Fatal(st)
	}
	serveProgram(t, ctx, dir, desktop.Hello{Permissions: desktop.Permissions{Accessibility: true, ScreenRecording: true},
		Hosts: []desktop.App{{BundleID: "example.term", Name: "Term"}}})
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := turn.End(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestComputerPathStartsNothing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	bin := t.TempDir()
	starters := []string{"open", "osascript", "curl", "ditto", "codesign", "plutil", "biv-computer"}
	for _, name := range starters {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n: > \"$0.called\"\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := shortDir(t)
	s, err := supervise.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctl, _ := newWaitTurn(t, s, dir)
	supervise.SetWait(s, 0)
	turn := ctl.Turn(s, dir, "one")
	if _, err := turn.Client(ctx, false); !errors.Is(err, desktop.ErrUnavailable) {
		t.Fatal(err)
	}
	if err := errors.Join(turn.End(ctx), s.Close()); err != nil {
		t.Fatal(err)
	}
	for _, name := range starters {
		if _, err := os.Stat(filepath.Join(bin, name+".called")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was started", name)
		}
	}
	err = filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range f.Imports {
			switch p, _ := strconv.Unquote(spec.Path.Value); p {
			case "os/exec", "net/http":
				t.Errorf("%s imports %s", path, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
