package conn

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

type record struct {
	Conn, Event, Dir string
	Msg              p.Message
}

type opening struct {
	c   *Client
	err error
}
type outcome struct {
	value any
	err   error
}
type player struct {
	ctx         context.Context
	cfg         Config
	path        string
	dials       chan net.Conn
	opened      chan opening
	client      *Client
	peer        net.Conn
	reader      *bufio.Reader
	method, ids map[string]string
	results     map[string]chan outcome
	stopExport  context.CancelFunc
	state       view.State
	engine      []p.Feature
}

func TestRecordedConversations(t *testing.T) {
	files, err := filepath.Glob("../../../core/protocol/testdata/flows/*.jsonl")
	if err != nil || len(files) < 13 {
		t.Fatalf("recordings: %v (%v)", files, err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var rows []record
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				rows = append(rows, unmarshal[record](t, []byte(line)))
			}
			synctest.Test(t, func(t *testing.T) { replay(t, name, rows) })
		})
	}
}

func unmarshal[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func take[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v, ok := <-ch:
		if ok {
			return v
		}
		t.Fatal("unexpected end of stream")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var zero T
	return zero
}

func credential(t *testing.T, socket, token string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "capability.json")
	raw, err := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": token})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func newPlayer(ctx context.Context, t *testing.T, name string, rows []record) *player {
	s := &player{ctx: ctx, dials: make(chan net.Conn, 1), opened: make(chan opening, 1), results: map[string]chan outcome{}}
	s.cfg = Config{Socket: filepath.Join(t.TempDir(), "core-rpc.sock"), Dial: func(ctx context.Context, network, path string) (net.Conn, error) {
		if network != "unix" || path != s.cfg.Socket {
			return nil, errors.New("wrong socket")
		}
		select {
		case c := <-s.dials:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}, Wait: func(ctx context.Context, d time.Duration) error { return ctx.Err() }}
	s.path = credential(t, s.cfg.Socket, "test-credential")
	var saved p.AttachParams
	for _, r := range rows {
		if r.Conn != name || r.Dir != "to_engine" {
			continue
		}
		if r.Msg.Method == "session/initialize" {
			h := unmarshal[p.InitializeParams](t, r.Msg.Params)
			s.cfg.Client = h.Client
		}
		if r.Msg.Method == "session/attach" {
			saved = unmarshal[p.AttachParams](t, r.Msg.Params)
			break
		}
	}
	go func() { c, err := Open(ctx, s.cfg, s.path, saved); s.opened <- opening{c, err} }()
	return s
}

func replay(t *testing.T, name string, rows []record) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	screens := map[string]*player{}
	defer func() {
		cancel()
		for _, s := range screens {
			if s.client != nil {
				s.client.Close()
			}
			if s.peer != nil {
				s.peer.Close()
			}
		}
	}()
	for n, r := range rows {
		s := screens[r.Conn]
		switch {
		case r.Event == "connect":
			if s != nil && !take(t, ctx, s.client.Events()).Reconnecting {
				t.Fatal("expected reconnect attempt")
			}
			if s == nil {
				s = newPlayer(ctx, t, r.Conn, rows[n:])
				screens[r.Conn] = s
			}
			client, peer := net.Pipe()
			s.peer, s.reader = peer, bufio.NewReader(peer)
			context.AfterFunc(ctx, func() { peer.Close() })
			s.ids, s.method = map[string]string{}, map[string]string{}
			s.dials <- client
		case r.Event == "disconnect":
			s.peer.Close()
			if e := take(t, ctx, s.client.Events()); e.Disconnected == nil {
				t.Fatalf("expected disconnect, got %+v", e)
			}
		case r.Dir == "to_engine":
			s.outgoing(t, r.Msg)
		case r.Dir == "to_screen":
			s.incoming(t, r.Msg)
		default:
			t.Fatalf("unexpected row %d: %+v", n+1, r)
		}
		if name == "slow-client" && r.Conn == "s" && r.Msg.Method == "item/delta" {
			f := screens["f"].state
			if f.Seq != s.state.Seq || f.Items["item-summary"].Text != s.state.Items["item-summary"].Text {
				t.Fatal("merged and individual text differ before completion")
			}
		}
	}
	for who, s := range screens {
		checkFinal(t, name, who, s.state)
	}
}

func (s *player) outgoing(t *testing.T, want p.Message) {
	t.Helper()
	expected := want
	switch want.Method {
	case "session/initialize":
		h := unmarshal[p.InitializeParams](t, want.Params)
		h.Credential = "test-credential"
		h.Features = p.Features
		expected.Params = raw(t, h)
	case "session/attach":
	case "request/cancel":
		target := unmarshal[p.CancelParams](t, want.Params)
		expected.Params = raw(t, p.CancelParams{ID: s.ids[target.ID]})
		s.stopExport()
	default:
		s.startCall(t, want)
	}
	b, err := s.reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("reading %s: %v", want.Method, err)
	}
	got, fault := p.Decode(b)
	if fault != nil {
		t.Fatal(fault)
	}
	if want.ID != "" {
		if got.ID == "" {
			t.Fatal("missing request ID")
		}
		for _, id := range s.ids {
			if id == got.ID {
				t.Fatalf("reused id %s", id)
			}
		}
		s.ids[want.ID], s.method[want.ID] = got.ID, want.Method
		expected.ID = got.ID
	}
	equalJSON(t, raw(t, got), raw(t, expected))
}

func (s *player) incoming(t *testing.T, m p.Message) {
	t.Helper()
	id := m.ID
	if id != "" {
		m.ID = s.ids[id]
	}
	b, err := p.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.peer.Write(b); err != nil {
		t.Fatal(err)
	}
	switch {
	case m.Method != "":
		e := take(t, s.ctx, s.client.Events())
		if e.Notification == nil {
			t.Fatalf("missing %s", m.Method)
		}
		equalJSON(t, raw(t, e.Notification), raw(t, m))
		for range 2 {
			if err = s.state.Apply(*e.Notification); err != nil {
				t.Fatal(err)
			}
		}
		checkChange(t, &s.state, m)
	case s.method[id] == "session/initialize":
		s.engine = unmarshal[p.InitializeResult](t, m.Result).Features
	case s.method[id] == "session/attach":
		if s.client == nil {
			r := take(t, s.ctx, s.opened)
			if r.err != nil {
				t.Fatal(r.err)
			}
			s.client = r.c
		}
		a := take(t, s.ctx, s.client.Events()).Attach
		if a == nil {
			t.Fatal("missing attach")
		}
		want := unmarshal[p.AttachResult](t, m.Result)
		if !reflect.DeepEqual(*a, want) {
			t.Fatalf("attach: %+v, want %+v", a, want)
		}
		if a.Mode == p.AttachSnapshot {
			if err = s.state.Reset(*a); err != nil {
				t.Fatal(err)
			}
		} else if s.state.Seq != a.From {
			t.Fatal("replay skipped changes")
		}
		if got := s.client.Initialized().Features; !slices.Equal(got, s.engine) {
			t.Fatalf("initialized features %v, want %v", got, s.engine)
		}
	default:
		r := take(t, s.ctx, s.results[id])
		delete(s.results, id)
		if s.method[id] == "thread/export" && errors.Is(r.err, context.Canceled) {
			return
		}
		if m.Error != nil {
			if !reflect.DeepEqual(m.Error, r.err) {
				t.Fatalf("error: %v, want %v", r.err, m.Error)
			}
			return
		}
		if r.err != nil {
			t.Fatal(r.err)
		}
		want := reflect.New(reflect.TypeOf(r.value))
		if err = json.Unmarshal(m.Result, want.Interface()); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(r.value, want.Elem().Interface()) {
			t.Fatalf("%s result mismatch", s.method[id])
		}
	}
}

func raw(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func equalJSON(t *testing.T, a, b []byte) {
	t.Helper()
	if !reflect.DeepEqual(unmarshal[any](t, a), unmarshal[any](t, b)) {
		t.Fatalf("got %s\nwant %s", a, b)
	}
}
