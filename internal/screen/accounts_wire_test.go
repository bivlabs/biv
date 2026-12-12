package screen

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/view"
)

type accountWire struct {
	net.Conn
	r *bufio.Reader
}

func (w accountWire) receive(t *testing.T, method string) p.Message {
	t.Helper()
	line, err := w.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	m, fault := p.Decode(line)
	if fault != nil || m.Method != method {
		t.Fatalf("wanted %s, got %s (%v)", method, m.Method, fault)
	}
	return m
}

func (w accountWire) send(t *testing.T, m p.Message) {
	t.Helper()
	line, err := p.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(line); err != nil {
		t.Fatal(err)
	}
}

type accountTape struct {
	cfg      conn.Config
	dials    chan accountWire
	main     accountWire
	task     *conn.Client
	m        *Model
	replies  map[string]p.Message
	requests map[string]p.Message
	updates  []p.Message
	keys     map[string]bool
	state    view.State
}

func readAccountTape(t *testing.T) *accountTape {
	t.Helper()
	s := &accountTape{requests: map[string]p.Message{}, replies: map[string]p.Message{}, dials: make(chan accountWire, 1), keys: map[string]bool{}}
	b, err := os.ReadFile("../../core/protocol/testdata/flows/accounts.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var row struct {
			Dir string
			Msg p.Message
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		switch {
		case row.Dir == "to_engine":
			s.requests[row.Msg.ID] = row.Msg
		case row.Dir == "to_screen" && row.Msg.Method != "":
			s.updates = append(s.updates, row.Msg)
		case row.Dir == "to_screen":
			s.replies[row.Msg.ID] = row.Msg
		}
	}
	return s
}

func (s *accountTape) hello(t *testing.T, w accountWire, token string, management bool) {
	t.Helper()
	r := w.receive(t, "session/initialize")
	var hello p.InitializeParams
	if err := json.Unmarshal(r.Params, &hello); err != nil || hello.Credential != token || hello.Features == nil || len(hello.Features) != 0 {
		t.Fatal("wrong credential or features")
	}
	reply := s.replies["init"]
	reply.ID = r.ID
	w.send(t, reply)
}

func (s *accountTape) open(t *testing.T, statusFallback bool) {
	t.Helper()
	s.cfg = conn.Config{Socket: "fixture", Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		select {
		case s.dials <- accountWire{server, bufio.NewReader(server)}:
			return client, nil
		case <-ctx.Done():
			client.Close()
			server.Close()
			return nil, ctx.Err()
		}
	}}
	capFile := func(token string) string {
		path := filepath.Join(t.TempDir(), "cap.json")
		data := fmt.Sprintf(`{"version":1,"socket":"fixture","token":%q}`, token)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	taskFile := capFile("task-secret")
	result := make(chan error, 1)
	go func() {
		var err error
		s.task, err = conn.Open(ctx, s.cfg, taskFile, p.AttachParams{})
		result <- err
	}()
	s.main = <-s.dials
	t.Cleanup(func() { s.main.Close() })
	s.hello(t, s.main, "task-secret", false)
	r := s.main.receive(t, "session/attach")
	reply := s.replies["attach"]
	reply.ID = r.ID
	if statusFallback {
		var cut p.AttachResult
		if err := json.Unmarshal(reply.Result, &cut); err != nil {
			t.Fatal(err)
		}
		cut.Snapshot.Auth = nil
		reply.Result, _ = json.Marshal(cut)
	}
	s.main.send(t, reply)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.task.Close)
	s.m = New(Options{Workspace: "bookshop", DraftDir: t.TempDir(), Language: "en", Connection: s.task, ManagementCapability: capFile("manage-secret")}, nil)
	s.m.now = func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) }
	s.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if err := s.state.Reset(*(<-s.task.Events()).Attach); err != nil {
		t.Fatal(err)
	}
	_, cmd := s.m.Update(s.state)
	s.accountsStart(t, cmd, statusFallback)
}

func (s *accountTape) accountsStart(t *testing.T, cmd tea.Cmd, statusFallback bool) {
	t.Helper()
	msgs := make(chan tea.Msg, 64)
	var pending sync.WaitGroup
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		pending.Go(func() {
			m := c()
			if batch, ok := m.(tea.BatchMsg); ok {
				for _, next := range batch {
					run(next)
				}
				return
			}
			msgs <- m
		})
	}
	served := map[string]int{}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			line, err := s.main.r.ReadBytes('\n')
			if err != nil {
				return
			}
			m, fault := p.Decode(line)
			var result any
			switch {
			case fault != nil:
				t.Error(fault)
				return
			case m.Method == "auth/status" && statusFallback:
				reply := s.replies["status"]
				reply.ID = m.ID
				s.main.send(t, reply)
				served[m.Method]++
				continue
			case m.Method == "quota/read":
				result = p.QuotaResult{Windows: []p.QuotaWindow{}}
			case m.Method == "quota/usage":
				result = p.UsageReadResult{}
			case m.Method == "thread/moved":
				result = p.ThreadMovedResult{}
			default:
				t.Errorf("unexpected start-up call %s", m.Method)
				return
			}
			data, err := json.Marshal(result)
			if err != nil {
				t.Error(err)
				return
			}
			s.main.send(t, p.Message{ID: m.ID, Result: data})
			served[m.Method]++
		}
	}()
	run(cmd)
	pending.Wait()
	close(msgs)
	if err := s.main.SetReadDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	<-stopped
	if err := s.main.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	for m := range msgs {
		s.m.Update(m)
	}
	if len(s.dials) != 0 {
		t.Fatal("opened another connection despite known snapshot")
	}
	if want := map[bool]int{false: 0, true: 1}[statusFallback]; served["auth/status"] != want {
		t.Fatalf("status reads %d, want %d", served["auth/status"], want)
	}
}

func (s *accountTape) exchange(t *testing.T, id string, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatalf("missing command for %s", id)
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	w := s.main
	if id != "status" {
		w = <-s.dials
		defer w.Close()
		s.hello(t, w, "manage-secret", true)
	}
	want := s.requests[id]
	got := w.receive(t, want.Method)
	var a, b map[string]any
	if err := json.Unmarshal(want.Params, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got.Params, &b); err != nil {
		t.Fatal(err)
	}
	if _, ok := a["request_key"]; ok {
		key, _ := b["request_key"].(string)
		if key == "" || s.keys[key] {
			t.Fatal("missing or reused request key")
		}
		s.keys[key], a["request_key"] = true, key
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("%s params: got %v, want %v", id, b, a)
	}
	reply := s.replies[id]
	reply.ID = got.ID
	w.send(t, reply)
	if id != "status" {
		if _, err := w.r.ReadByte(); err != io.EOF {
			t.Fatalf("management socket outlived %s: %v", id, err)
		}
	}
	_, next := s.m.Update(<-result)
	return next
}

func (s *accountTape) update(t *testing.T, i int) {
	t.Helper()
	s.main.send(t, s.updates[i])
	if err := s.state.Apply(*(<-s.task.Events()).Notification); err != nil {
		t.Fatal(err)
	}
	s.m.Update(s.state)
}

func (s *accountTape) frame(t *testing.T, want string) {
	t.Helper()
	content := s.m.View().Content
	if !strings.Contains(content, want) || strings.Contains(content, "secret") || strings.Contains(content, "fixture-login") || strings.Contains(content, "test-credential") {
		t.Fatalf("wrong public frame; wanted %q without private values: %s", want, content)
	}
}
