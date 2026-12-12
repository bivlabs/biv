package cli_test

import (
	"bufio"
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
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/screen"
)

func newScreenHome(t *testing.T) setupHome {
	t.Helper()
	t.Setenv("TMPDIR", "/tmp")
	h := newSetupHome(t)
	h.data = t.TempDir()
	return h
}

type screenPeer struct {
	mu        sync.Mutex
	calls     []string
	workspace string
	pairing   string
}

func serveScreen(t *testing.T, socket, workspace string) *screenPeer {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	peer := &screenPeer{workspace: workspace}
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
				if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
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

func (s *screenPeer) serve(c net.Conn) error {
	r := bufio.NewReader(c)
	var token string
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
			token = q.Credential
			s.mu.Lock()
			decision := s.pairing != "" && token == s.pairing
			s.mu.Unlock()
			if q.Protocol != p.Version || q.Client.Name != "biv" || q.Client.Version == "" ||
				token != "fixture-task" && token != "fixture-manage" && !decision || q.Features == nil || len(q.Features) != 0 {
				return errors.New("wrong client identity, credential or grant scope")
			}
			if err := s.reply(c, req.ID, p.InitializeResult{Protocol: p.Version, Incarnation: "test", Features: p.CommonFeatures(p.Features, q.Features)}); err != nil || decision {
				return err
			}
			s.mu.Lock()
			s.calls = append(s.calls, req.Method)
			s.mu.Unlock()
			continue
		case "approval/pair":
			var q p.ApprovalPairParams
			if err := json.Unmarshal(req.Params, &q); err != nil || token != "fixture-task" || q.Workspace == "" {
				return errors.New("wrong pairing request")
			}
			s.mu.Lock()
			s.pairing = p.PairingResponse("fresh", q.Workspace, "fixture-manage")
			s.mu.Unlock()
			if err := s.reply(c, req.ID, p.ApprovalPairResult{Workspace: q.Workspace, Challenge: "fresh"}); err != nil {
				return err
			}
			continue
		case "session/attach":
			result = p.AttachResult{Incarnation: "test", Mode: p.AttachSnapshot, Snapshot: &p.Snapshot{}}
		case "thread/start":
			var q p.ThreadStartParams
			if err := json.Unmarshal(req.Params, &q); err != nil || q.RequestKey == "" {
				return errors.New("missing thread start key")
			}
			result = p.ThreadResult{Thread: p.Thread{ID: "new", Workspace: q.Workspace}}
		case "turn/start":
			var q p.TurnStartParams
			if err := json.Unmarshal(req.Params, &q); err != nil || q.Thread != "new" || q.Text == "" || q.RequestKey == "" {
				return errors.New("incomplete first task")
			}
			result = p.TurnResult{Turn: p.Turn{Thread: q.Thread, ID: "first", State: p.TurnCompleted}}
		case "thread/list":
			var q p.ThreadListParams
			if err := json.Unmarshal(req.Params, &q); err != nil || q.Workspace == "" {
				return errors.New("wrong workspace filter")
			}
			result = p.ThreadListResult{}
			if q.Workspace == s.workspace {
				result = p.ThreadListResult{Threads: []p.Thread{{ID: "older", Workspace: q.Workspace},
					{ID: "newest", Workspace: q.Workspace, UpdatedAt: time.Unix(100, 0)}}}
			}
		case "thread/read":
			var q p.ThreadReadParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			if q.Thread != "newest" && q.Thread != "selected" {
				return fmt.Errorf("opened the wrong conversation: %s", q.Thread)
			}
			result = p.ThreadReadResult{Thread: p.Thread{ID: q.Thread, Workspace: s.workspace}}
		case p.ThreadRemindersMethod:
			var q p.ThreadRemindersParams
			if err := json.Unmarshal(req.Params, &q); err != nil || q.Thread != "newest" && q.Thread != "selected" {
				return fmt.Errorf("read the reminders of the wrong conversation: %s", q.Thread)
			}
			result = p.ThreadRemindersResult{Through: time.Unix(200, 0).UTC(), Fired: []p.ReminderFired{}}
		case "auth/logout":
			result = p.AuthStatusResult{}
		default:
			return fmt.Errorf("unexpected screen method %s", req.Method)
		}
		if req.Method != "session/initialize" && (token == "fixture-manage") != (req.Method == "auth/logout") {
			return fmt.Errorf("wrong credential for %s", req.Method)
		}
		s.mu.Lock()
		s.calls = append(s.calls, req.Method)
		s.mu.Unlock()
		if err := s.reply(c, req.ID, result); err != nil {
			return err
		}
	}
}

func (s *screenPeer) reply(c net.Conn, id string, result any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	wire, err := p.Encode(p.Message{ID: id, Result: data})
	if err != nil {
		return err
	}
	_, err = c.Write(wire)
	return err
}

func TestScreenRPC(t *testing.T) {
	h := newScreenHome(t)
	const folder = "/nonexistent/remote/workspace"
	socket := filepath.Join(h.data, "core-rpc.sock")
	reg := activation.Registration{Version: 1, Executable: h.bivCore, SHA256: fileDigest(t, h.bivCore), Directory: h.data,
		CapabilityFile: filepath.Join(h.dir, "unused-http"), ManagementCapabilityFile: filepath.Join(h.dir, "unused-http-manage"),
		RPCCapabilityFile: filepath.Join(h.dir, "task"), RPCManagementCapabilityFile: filepath.Join(h.dir, "manage")}
	if err := activation.WriteRegistration(h.registration(), reg); err != nil {
		t.Fatal(err)
	}
	deliver := func(path, token string) {
		t.Helper()
		data := fmt.Sprintf(`{"version":1,"socket":%q,"token":%q}`, socket, token)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deliver(reg.RPCCapabilityFile, "fixture-task")
	deliver(reg.RPCManagementCapabilityFile, "fixture-manage")
	peer := serveScreen(t, socket, folder)
	var account bool
	var workspace string
	t.Cleanup(cli.SetOpenScreen(func(ctx context.Context, o screen.Options) error {
		if o.Workspace != workspace || o.ManagementCapability != reg.RPCManagementCapabilityFile {
			return errors.New("wrong workspace or account delivery")
		}
		if !account {
			return nil
		}
		a, err := o.Connection.OpenAccounts(ctx, o.ManagementCapability)
		if err != nil {
			return err
		}
		defer a.Close()
		_, err = a.Logout(ctx, p.AuthLogoutParams{Provider: "fixture", RequestKey: "test"})
		return err
	}))
	for _, tc := range []struct {
		folder string
		flags  []string
		calls  []string
	}{
		{folder, nil, []string{"thread/list", "thread/read", "thread/reminders"}},
		{folder + "/empty", nil, []string{"thread/list", "thread/start"}},
		{folder, []string{"-c"}, []string{"thread/list", "thread/read", "thread/reminders"}},
		{folder, []string{"-r"}, []string{"thread/list"}},
		{folder, []string{"--session", "selected"}, []string{"thread/read", "thread/reminders"}},
		{folder, []string{"--core-socket", socket, "--capability-file", reg.RPCCapabilityFile,
			"--management-capability-file", reg.RPCManagementCapabilityFile}, []string{"thread/list", "thread/read", "thread/reminders", "session/initialize", "auth/logout"}},
	} {
		workspace = tc.folder
		account = slices.Contains(tc.calls, "auth/logout")
		if account {
			if err := os.WriteFile(h.registration(), []byte("not a registration"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		args := append([]string{"--workspace", workspace}, tc.flags...)
		err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		peer.mu.Lock()
		calls := peer.calls
		peer.calls = nil
		peer.mu.Unlock()
		if want := append([]string{"session/initialize", "session/attach"}, tc.calls...); !slices.Equal(calls, want) {
			t.Fatalf("%v: methods %v, want %v", args, calls, want)
		}
	}
}

func TestScreenRPCTerminalPath(t *testing.T) {
	h := newScreenHome(t)
	socket := filepath.Join(h.data, "core-rpc.sock")
	reg := activation.Registration{Version: 1, Executable: h.bivCore, SHA256: fileDigest(t, h.bivCore), Directory: h.data,
		CapabilityFile: filepath.Join(h.dir, "unused-http"), ManagementCapabilityFile: filepath.Join(h.dir, "unused-http-manage"),
		RPCCapabilityFile: filepath.Join(h.dir, "task"), RPCManagementCapabilityFile: filepath.Join(h.dir, "manage")}
	if err := activation.WriteRegistration(h.registration(), reg); err != nil {
		t.Fatal(err)
	}
	for path, token := range map[string]string{reg.RPCCapabilityFile: "fixture-task", reg.RPCManagementCapabilityFile: "fixture-manage"} {
		if err := os.WriteFile(path, fmt.Appendf(nil, `{"version":1,"socket":%q,"token":%q}`, socket, token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const folder = "/nonexistent/remote/workspace"
	serveScreen(t, socket, folder)
	var handed *string
	t.Cleanup(cli.SetOpenScreen(func(_ context.Context, o screen.Options) error {
		handed = o.ExecutionPath
		return nil
	}))
	terminal := h.dir + ":/terminal/bin:/usr/bin:/bin"
	tooLong := terminal + ":" + strings.Repeat("/x", p.MaxExecutionPath/2)
	explicit := []string{"--core-socket", socket, "--capability-file", reg.RPCCapabilityFile}
	for _, tc := range []struct {
		path  string
		flags []string
		want  *string
	}{
		{terminal, nil, &terminal},
		{tooLong, nil, nil},
		{terminal, explicit, nil},
	} {
		t.Setenv("PATH", tc.path)
		handed = new("unset")
		args := append([]string{"--workspace", folder}, tc.flags...)
		if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); err != nil {
			t.Fatalf("%d bytes of PATH, %v: %v", len(tc.path), tc.flags, err)
		}
		if (handed == nil) != (tc.want == nil) || tc.want != nil && *handed != *tc.want {
			t.Fatalf("%d bytes of PATH, %v: handed %v", len(tc.path), tc.flags, handed)
		}
	}
}
