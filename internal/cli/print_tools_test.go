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

type printToolsPeer struct {
	mu                            sync.Mutex
	starts                        []json.RawMessage
	notOffered                    []string
	leaveOpened, leaveLeft        []json.RawMessage
	leaveForkMarked, leaveRefused bool
}

const printToolsUnknown = "no_such_tool"

func printToolsServe(t *testing.T, socket, workspace string, notOffered []string) *printToolsPeer {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	peer := &printToolsPeer{notOffered: notOffered}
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
				if err := peer.serve(c, workspace); err != nil {
					t.Error(err)
				}
			})
		}
	})
	t.Cleanup(func() { listener.Close(); workers.Wait() })
	return peer
}

func (s *printToolsPeer) serve(c net.Conn, workspace string) error {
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
			if err := json.Unmarshal(req.Params, &q); err != nil || q.Workspace != workspace {
				return fmt.Errorf("thread start for %q: %v", q.Workspace, err)
			}
			s.mu.Lock()
			s.leaveOpened = append(s.leaveOpened, slices.Clone(req.Params))
			s.mu.Unlock()
			result = p.ThreadResult{Thread: p.Thread{ID: "new", Workspace: q.Workspace}}
		case "thread/list":
			result = p.ThreadListResult{Threads: []p.Thread{{ID: "old", Workspace: workspace, Turns: 1, LastState: p.TurnCompleted}}}
		case "thread/read":
			result = p.ThreadReadResult{Thread: p.Thread{ID: "old", Workspace: workspace, Turns: 1},
				Turns: []p.Turn{{ID: "before", Thread: "old", State: p.TurnCompleted}}}
		case "thread/fork":
			s.mu.Lock()
			s.leaveOpened = append(s.leaveOpened, slices.Clone(req.Params))
			marked := s.leaveForkMarked
			s.mu.Unlock()
			result = p.ThreadResult{Thread: p.Thread{ID: "new", Workspace: workspace, RemoveOnLeave: marked}}
		case "thread/leave":
			s.mu.Lock()
			s.leaveLeft = append(s.leaveLeft, slices.Clone(req.Params))
			refused := s.leaveRefused
			s.mu.Unlock()
			result = p.ThreadLeaveResult{Removed: true}
			if refused {
				refusal = &p.Error{Code: p.CodeInternal, Message: "leave failed"}
			}
		case "turn/start":
			var q p.TurnStartParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			s.mu.Lock()
			s.starts = append(s.starts, slices.Clone(req.Params))
			s.mu.Unlock()
			result = p.TurnResult{Turn: p.Turn{Thread: "new", ID: "first", State: p.TurnCompleted}}
			if q.Options != nil && slices.Contains(q.Options.Tools, printToolsUnknown) {
				refusal = &p.Error{Code: p.CodeInvalidParams, Message: "unknown tool"}
			}
		case p.TurnReceiptMethod:
			result = p.TurnReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunDone, Report: "done"}, Turn: "first", Thread: "new", Cut: 1,
				ToolsNotOffered: s.notOffered}
		default:
			return fmt.Errorf("unexpected method %s", req.Method)
		}
		reply := p.Message{ID: req.ID, Error: refusal}
		if refusal == nil {
			data, err := json.Marshal(result)
			if err != nil {
				return err
			}
			reply.Result = data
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

func printToolsSetup(t *testing.T, notOffered []string) (*printToolsPeer, []string) {
	t.Helper()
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
	data := fmt.Sprintf(`{"version":1,"socket":%q,"token":"fixture-task"}`, socket)
	if err := os.WriteFile(token, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return printToolsServe(t, socket, workspace, notOffered), []string{"--core-socket", socket, "--capability-file", token}
}

func printToolsRun(t *testing.T, args []string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var out, errs bytes.Buffer
	err := Run(ctx, args, Streams{In: strings.NewReader(""), Out: &out, Err: &errs})
	return out.String(), err
}

func TestPrintToolsFlagsReachTurnStart(t *testing.T) {
	peer, conn := printToolsSetup(t, nil)
	for _, tc := range []struct {
		flags   []string
		options string
	}{
		{nil, ""},
		{[]string{"--no-tools"}, `{"no_tools":true}`},
		{[]string{"--tools", "read_file,list_files"}, `{"tools":["read_file","list_files"]}`},
		{[]string{"--tools", "read_file", "--tools", "mcp__svc__lookup,search_web"}, `{"tools":["read_file","mcp__svc__lookup","search_web"]}`},
	} {
		args := slices.Concat(conn, []string{"-p", "--json"}, tc.flags, []string{"hello"})
		if _, err := printToolsRun(t, args); err != nil || ExitCode(err) != ExitCompleted {
			t.Fatalf("%v: %v", tc.flags, err)
		}
		peer.mu.Lock()
		var wire map[string]json.RawMessage
		err := json.Unmarshal(peer.starts[len(peer.starts)-1], &wire)
		peer.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if got, has := wire["options"]; has != (tc.options != "") || string(got) != tc.options {
			t.Fatalf("%v: options %s, want %s", tc.flags, got, tc.options)
		}
	}
}

func TestPrintToolsRefusesBadInputBeforeSending(t *testing.T) {
	peer, conn := printToolsSetup(t, nil)
	many := make([]string, p.MaxTurnTools+1)
	for i := range many {
		many[i] = fmt.Sprintf("t%d", i)
	}
	for _, flags := range [][]string{
		{"-p", "--tools", "read file", "hello"},
		{"-p", "--tools", "read_file,read_file", "hello"},
		{"-p", "--tools", "read_file,", "hello"},
		{"-p", "--tools", strings.Join(many, ","), "hello"},
		{"-p", "--tools", "read_file", "--no-tools", "hello"},
		{"-p", "--resume", "--no-tools"},
		{"-p", "--resume", "--tools", "read_file"},
		{"--no-tools"},
	} {
		if _, err := printToolsRun(t, slices.Concat(conn, flags)); ExitCode(err) != ExitUsage {
			t.Fatalf("%v: exit %d (%v)", flags, ExitCode(err), err)
		}
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.starts) != 0 {
		t.Fatalf("refused input sent %d turns", len(peer.starts))
	}
}

func TestPrintToolsUnknownNameExitsOneAndNotOfferedIsShown(t *testing.T) {
	peer, conn := printToolsSetup(t, []string{"mcp__svc__lookup", "image_generation"})
	if _, err := printToolsRun(t, slices.Concat(conn, []string{"-p", "--tools", printToolsUnknown, "hello"})); ExitCode(err) != 1 {
		t.Fatalf("unknown tool: exit %d (%v)", ExitCode(err), err)
	}
	text, err := printToolsRun(t, slices.Concat(conn, []string{"-p", "--tools", "mcp__svc__lookup,image_generation,read_file", "hello"}))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 2 || lines[0] != "done" || !strings.HasSuffix(lines[1], "mcp__svc__lookup, image_generation") {
		t.Fatalf("text %q", text)
	}
	raw, err := printToolsRun(t, slices.Concat(conn, []string{"-p", "--json", "--tools", "mcp__svc__lookup,read_file", "hello"}))
	if err != nil {
		t.Fatal(err)
	}
	var receipt p.TurnReceipt
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil || !slices.Equal(receipt.ToolsNotOffered, peer.notOffered) {
		t.Fatalf("json %s: %v", raw, err)
	}
}
