package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

type runNamesPeer struct {
	mu       sync.Mutex
	conflict bool
	seen     []p.Message
}

func runNamesServe(t *testing.T, socket string) *runNamesPeer {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	peer := &runNamesPeer{}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					t.Error(err)
				}
				return
			}
			workers.Go(func() {
				defer c.Close()
				if err := c.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
					t.Error(err)
					return
				}
				if err := peer.serve(c); err != nil {
					t.Error(err)
				}
			})
		}
	})
	t.Cleanup(func() { listener.Close(); workers.Wait() })
	return peer
}

func (s *runNamesPeer) serve(c net.Conn) error {
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		req, fault := p.Decode(line)
		if fault != nil {
			return fault
		}
		s.mu.Lock()
		s.seen = append(s.seen, p.Message{Method: req.Method, Params: slices.Clone(req.Params)})
		conflict := s.conflict
		s.mu.Unlock()
		var result any
		var refusal *p.Error
		switch req.Method {
		case "session/initialize":
			var q p.InitializeParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			result = p.InitializeResult{Protocol: p.Version, Incarnation: "test", Features: p.CommonFeatures(p.Features, q.Features)}
		case "session/attach":
			result = p.AttachResult{Incarnation: "test", Mode: p.AttachSnapshot, Snapshot: &p.Snapshot{}}
		case "thread/start":
			var q p.ThreadStartParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			result = p.ThreadResult{Thread: p.Thread{ID: "new", Workspace: q.Workspace}}
		case "turn/start":
			if conflict {
				refusal = &p.Error{Code: p.CodeBiv, Message: "conflict", Data: &p.ErrorData{Kind: p.ErrConflict}}
				break
			}
			result = p.TurnResult{Turn: p.Turn{Thread: "new", ID: "first", State: p.TurnCompleted}}
		case p.TurnReceiptMethod:
			result = p.TurnReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunDone, Report: "done"}, Turn: "first", Thread: "new", Cut: 1}
		case "thread/list":
			var q p.ThreadListParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			page := p.ThreadListResult{Threads: []p.Thread{{ID: "one", Workspace: q.Workspace, Name: "nightly-build", Origin: "cron"}}, Next: "page-2"}
			if q.Cursor == "page-2" {
				page = p.ThreadListResult{Threads: []p.Thread{{ID: "two", Workspace: q.Workspace, Name: "weekly", Origin: "cron"}}}
			}
			result = page
		default:
			return fmt.Errorf("unexpected method %s", req.Method)
		}
		reply := p.Message{ID: req.ID, Error: refusal}
		if refusal == nil {
			if reply.Result, err = json.Marshal(result); err != nil {
				return err
			}
		}
		wire, err := p.Encode(reply)
		if err != nil {
			return err
		}
		if _, err := c.Write(wire); err != nil {
			return err
		}
	}
}

func (s *runNamesPeer) take() []p.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := s.seen
	s.seen = nil
	return seen
}

func runNamesParams[T any](t *testing.T, seen []p.Message, method string) []T {
	t.Helper()
	var out []T
	for _, m := range seen {
		if m.Method != method {
			continue
		}
		var v T
		if err := json.Unmarshal(m.Params, &v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func TestRunNamesCommands(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(workspace)
	dir := t.TempDir()
	socket, token := filepath.Join(dir, "core-rpc.sock"), filepath.Join(dir, "task")
	if err := os.WriteFile(token, fmt.Appendf(nil, `{"version":1,"socket":%q,"token":"fixture-task"}`, socket), 0o600); err != nil {
		t.Fatal(err)
	}
	peer := runNamesServe(t, socket)
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		var out, errs bytes.Buffer
		err := Run(ctx, append([]string{"--core-socket", socket, "--capability-file", token}, args...),
			Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
		return out.String(), err
	}

	t.Run("named print", func(t *testing.T) {
		if _, err := run("-p", "--json", "--name", "nightly-build", "--came-from", "cron", "--request-id", "job-7", "hello"); err != nil {
			t.Fatal(err)
		}
		seen := peer.take()
		threads := runNamesParams[p.ThreadStartParams](t, seen, "thread/start")
		turns := runNamesParams[map[string]json.RawMessage](t, seen, "turn/start")
		if len(threads) != 1 || threads[0].RequestKey != "job-7" || len(turns) != 1 ||
			string(turns[0]["request_key"]) != `"job-7"` || string(turns[0]["options"]) != `{"name":"nightly-build","origin":"cron"}` {
			t.Fatalf("thread starts %+v, turn starts %s", threads, turns)
		}
	})
	t.Run("plain print", func(t *testing.T) {
		if _, err := run("-p", "--json", "hello"); err != nil {
			t.Fatal(err)
		}
		seen := peer.take()
		threads := runNamesParams[p.ThreadStartParams](t, seen, "thread/start")
		turns := runNamesParams[map[string]json.RawMessage](t, seen, "turn/start")
		if len(threads) != 1 || len(turns) != 1 || threads[0].RequestKey == "" ||
			string(turns[0]["request_key"]) == `"`+threads[0].RequestKey+`"` {
			t.Fatalf("thread starts %+v, turn starts %s", threads, turns)
		}
		if _, has := turns[0]["options"]; has {
			t.Fatalf("a plain run sent options: %s", turns[0]["options"])
		}
	})
	t.Run("conflict", func(t *testing.T) {
		peer.mu.Lock()
		peer.conflict = true
		peer.mu.Unlock()
		defer func() { peer.mu.Lock(); peer.conflict = false; peer.mu.Unlock() }()
		_, err := run("-p", "--json", "--name", "renamed", "--request-id", "job-7", "hello")
		if code := ExitCode(err); code != ExitError {
			t.Fatalf("conflict exit %d (%v), want %d", code, err, ExitError)
		}
		peer.take()
	})
	t.Run("refused before connecting", func(t *testing.T) {
		for _, args := range [][]string{
			{"--name", "nightly-build", "status"},
			{"--came-from", "cron", "status"},
			{"--request-id", "job-7", "status"},
			{"-p", "--resume", "--name", "nightly-build"},
			{"-p", "-c", "--request-id", "job-7", "hello"},
			{"-p", "--resume", "--request-id", "job-7"},
			{"-p", "--image", filepath.Join(dir, "missing.png"), "--request-id", "job-7", "hello"},
			{"-p", "--name", " lead", "hello"},
			{"-p", "--came-from", "two\nlines", "hello"},
			{"-p", "--name", strings.Repeat("x", 121), "hello"},
			{"-p", "--request-id", "not an id", "hello"},
			{"sessions", "list", "--name", "trail "},
			{"sessions", "list", "extra"},
		} {
			if _, err := run(args...); ExitCode(err) != ExitUsage {
				t.Errorf("%q: exit %d (%v), want %d", args, ExitCode(err), err, ExitUsage)
			}
		}
		if seen := peer.take(); len(seen) != 0 {
			t.Fatalf("refused commands reached the engine: %+v", seen)
		}
	})
	t.Run("sessions list", func(t *testing.T) {
		out, err := run("sessions", "list", "--came-from", "cron")
		if err != nil {
			t.Fatal(err)
		}
		lists := runNamesParams[p.ThreadListParams](t, peer.take(), "thread/list")
		want := []p.ThreadListParams{{Workspace: workspace, Origin: "cron"}, {Workspace: workspace, Origin: "cron", Cursor: "page-2"}}
		if !slices.Equal(lists, want) {
			t.Fatalf("list params %+v, want %+v", lists, want)
		}
		var threads []p.Thread
		if err := json.Unmarshal([]byte(out), &threads); err != nil {
			t.Fatal(err, out)
		}
		if len(threads) != 2 || threads[0].ID != "one" || threads[0].Name != "nightly-build" || threads[1].ID != "two" || threads[1].Origin != "cron" {
			t.Fatalf("listed %+v", threads)
		}
	})
}
