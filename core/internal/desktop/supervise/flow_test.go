package supervise_test

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/desktop/desktoptools"
	"github.com/bivlabs/biv/core/internal/desktop/supervise"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

var flowReplies = map[string]string{
	desktop.TaskBeginMethod: `{}`,
	desktop.TaskEndMethod:   `{}`,
	desktop.ListMethod:      `{"apps":[{"bundle_id":"example.term","name":"Term"},{"bundle_id":"example.notes","name":"Notes"}]}`,
	desktop.ResolveMethod:   `{"bundle_id":"example.notes","role":"button","subrole":"","title":"","description":"Format","identifier":"format","secure_field":false}`,
	desktop.ActMethod:       `{"applied":true}`,
}

type flowStarter struct {
	thread  string
	starts  int
	methods chan string
	closed  chan struct{}
}

func (f *flowStarter) wanted(t *testing.T, ctx context.Context, dir string, st desktop.State) {
	t.Helper()
	if st.Wanted != f.thread {
		return
	}
	f.starts++
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(dir, "helper", "helper.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	hello := desktop.Hello{Permissions: desktop.Permissions{Accessibility: true, ScreenRecording: true},
		Hosts: []desktop.App{{BundleID: "example.term", Name: "Term"}}}
	if _, err := conn.Write(helloLine(t, dir, hello)); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(f.closed)
		dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
		for {
			var m protocol.Message
			if dec.Decode(&m) != nil {
				return
			}
			if m.Method == "" {
				continue
			}
			f.methods <- m.Method
			reply, ok := flowReplies[m.Method]
			if !ok {
				reply = `{}`
			}
			if enc.Encode(protocol.Message{JSONRPC: "2.0", ID: m.ID, Result: json.RawMessage(reply)}) != nil {
				return
			}
		}
	}()
}

func flowMethods(ch chan string) []string {
	var got []string
	for {
		select {
		case m := <-ch:
			got = append(got, m)
		default:
			return got
		}
	}
}

func TestWantedProgramActsAndLeavesAtTurnEnd(t *testing.T) {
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
	states := make(chan desktop.State, 64)
	ctl := new(desktop.Controller)
	s.BindController(ctl)
	if err := ctl.Observe(dir, func(st desktop.State) error { states <- st; return nil }); err != nil {
		t.Fatal(err)
	}
	if st := <-states; st != (desktop.State{}) {
		t.Fatal("not idle at the start", st)
	}
	turn := ctl.Turn(s, dir, "flow")
	notices := make(chan protocol.ComputerNotice, 64)
	turn.Notice = func(n protocol.ComputerNotice) error { notices <- n; return nil }

	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := consent.OpenSQL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	h := &desktoptools.Handlers{Turn: turn, Consent: store, Question: func(context.Context, provider.ToolCall) (string, error) {
		asked++
		return `{"choices":["allow"]}`, nil
	}}
	snapshot, err := desktoptools.Bind(registry.New[int, tools.Assessment]().Snapshot(), h)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snapshot.Bind(0)
	if err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		out    string
		danger int
		err    error
	}
	done := make(chan outcome, 1)
	call := provider.ToolCall{ID: "press", Name: desktoptools.Act, Arguments: json.RawMessage(`{"app":"example.notes","ref":"b1","action":"press"}`)}
	go func() {
		actx, a, err := h.Assess(ctx, call)
		if err != nil {
			done <- outcome{err: err}
			return
		}
		out, err := bound.Execute(actx, call)
		done <- outcome{out, len(a.Actions), err}
	}()

	starter := &flowStarter{thread: "flow", methods: make(chan string, 32), closed: make(chan struct{})}
	select {
	case st := <-states:
		if st.Wanted != "flow" || st.Available {
			t.Fatal("the action did not want the program first", st)
		}
		starter.wanted(t, ctx, dir, st)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var got outcome
	select {
	case got = <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got.err != nil || got.out != `{"applied":true}` || got.danger != 0 || asked != 1 || starter.starts != 1 {
		t.Fatalf("action %q, danger %d, err %v, asked %d, starts %d", got.out, got.danger, got.err, asked, starter.starts)
	}
	c, err := turn.Client(ctx, false)
	if err != nil || !slices.Equal(c.Hosts(), []desktop.App{{BundleID: "example.term", Name: "Term"}}) {
		t.Fatal("the hello's hosts did not reach the engine", err)
	}
	want := []string{desktop.TaskBeginMethod, desktop.ListMethod, desktop.ResolveMethod, desktop.ListMethod, desktop.ResolveMethod, desktop.ActMethod}
	if methods := flowMethods(starter.methods); !slices.Equal(methods, want) {
		t.Fatalf("program saw %v, want %v", methods, want)
	}

	if err := turn.End(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-starter.closed:
	case <-ctx.Done():
		t.Fatal("the turn's end left the program's socket open")
	}
	if methods := flowMethods(starter.methods); !slices.Equal(methods, []string{desktop.TaskEndMethod}) {
		t.Fatalf("program saw %v at the turn's end", methods)
	}
	var last desktop.State
	for len(states) > 0 {
		last = <-states
	}
	if last.Available || last.Wanted != "" {
		t.Fatal("the turn's end left the program wanted or available", last)
	}
	for len(notices) > 0 {
		if n := <-notices; n.Event == "computer_unavailable" || n.Event == "computer_refused" {
			t.Fatal("unexpected notice", n)
		}
	}
}
