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
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/skillsoff"
)

type skillsWirePeer struct {
	mu     sync.Mutex
	starts []json.RawMessage
	usage  *p.UsageSplit
}

func skillsWireServe(t *testing.T, socket, workspace string) *skillsWirePeer {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	peer := &skillsWirePeer{}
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

func (s *skillsWirePeer) serve(c net.Conn, workspace string) error {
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
			result = p.ThreadResult{Thread: p.Thread{ID: "new", Workspace: q.Workspace}}
		case "turn/start":
			s.mu.Lock()
			s.starts = append(s.starts, slices.Clone(req.Params))
			s.mu.Unlock()
			result = p.TurnResult{Turn: p.Turn{Thread: "new", ID: "first", State: p.TurnCompleted}}
		case p.TurnReceiptMethod:
			receipt := p.TurnReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunDone, Report: "done"}, Turn: "first", Thread: "new", Cut: 1}
			s.mu.Lock()
			receipt.Usage = s.usage
			s.mu.Unlock()
			result = receipt
		default:
			return fmt.Errorf("unexpected method %s", req.Method)
		}
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		wire, err := p.Encode(p.Message{ID: req.ID, Result: data})
		if err != nil {
			return err
		}
		if _, err := c.Write(wire); err != nil {
			return err
		}
	}
}

func skillsWireSetup(t *testing.T) (home, socket, token string, peer *skillsWirePeer) {
	t.Helper()
	t.Setenv("TMPDIR", "/tmp")
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(workspace)
	dir := t.TempDir()
	socket, token = filepath.Join(dir, "core-rpc.sock"), filepath.Join(dir, "task")
	data := fmt.Sprintf(`{"version":1,"socket":%q,"token":"fixture-task"}`, socket)
	if err := os.WriteFile(token, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, socket, token, skillsWireServe(t, socket, workspace)
}

func TestPrintJSONCarriesTheRunUsageSplit(t *testing.T) {
	_, socket, token, peer := skillsWireSetup(t)
	ten, four := int64(10), int64(4)
	want := &p.UsageSplit{Billing: "unmeasured", HelperRuns: 2,
		Lead: p.UsageTokens{Output: p.UsageCounter{Value: &ten, Reported: 1}}, Helpers: p.UsageTokens{Output: p.UsageCounter{Value: &four, Reported: 2}}}
	peer.mu.Lock()
	peer.usage = want
	peer.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var out, errs bytes.Buffer
	args := []string{"--core-socket", socket, "--capability-file", token, "-p", "--json", "hello"}
	if err := Run(ctx, args, Streams{In: strings.NewReader(""), Out: &out, Err: &errs}); err != nil {
		t.Fatal(err, errs.String())
	}
	var got p.TurnReceipt
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Outcome != p.RunDone || !reflect.DeepEqual(got.Usage, want) {
		t.Fatalf("receipt %s: %v", out.String(), err)
	}
}

func TestPrintTurnStartCarriesTheSwitchedOffPackSkills(t *testing.T) {
	home, socket, token, peer := skillsWireSetup(t)
	file, err := skillsoff.Path()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(file, home) {
		t.Fatalf("the skills file %q is outside the temporary home", file)
	}
	for _, tc := range []struct {
		name, file, options string
		stderr              bool
	}{
		{"no file", "", "", false},
		{"two pack skills", `{"version":1,"off":["pack/zeta","pack/alpha"],"workspaces":{"x":["workspace/y"]}}`, `{"skills_off":["pack/alpha","pack/zeta"]}`, false},
		{"none off", `{"version":1,"off":[]}`, "", false},
		{"unreadable", "not json", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.file == "" {
				_ = os.Remove(file)
			} else if err := os.WriteFile(file, []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var out, errs bytes.Buffer
			args := []string{"--core-socket", socket, "--capability-file", token, "-p", "--json", "hello"}
			if err := Run(ctx, args, Streams{In: strings.NewReader(""), Out: &out, Err: &errs}); err != nil {
				t.Fatal(err, errs.String())
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			if len(peer.starts) == 0 {
				t.Fatal("no turn/start reached the peer")
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(peer.starts[len(peer.starts)-1], &wire); err != nil {
				t.Fatal(err)
			}
			got, has := wire["options"]
			if has != (tc.options != "") || string(got) != tc.options || (errs.Len() > 0) != tc.stderr {
				t.Fatalf("options %q (present %v), want %q; stderr %q", got, has, tc.options, errs.String())
			}
		})
	}
}
