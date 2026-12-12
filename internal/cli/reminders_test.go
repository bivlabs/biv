package cli_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/cli"
)

type remindersPeer struct {
	mu    sync.Mutex
	asked []p.ThreadRemindersParams
}

func remindersServe(t *testing.T, peer *remindersPeer) (socket, capability string) {
	t.Helper()
	t.Setenv("TMPDIR", "/tmp")
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	socket, capability = filepath.Join(dir, "rpc.sock"), filepath.Join(dir, "task")
	data := fmt.Sprintf(`{"version":1,"socket":%q,"token":"fixture-task"}`, socket)
	if err := os.WriteFile(capability, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			c, err := listener.Accept()
			if err != nil {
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
	return socket, capability
}

func (s *remindersPeer) serve(c net.Conn) error {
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
			if err := json.Unmarshal(req.Params, &q); err != nil || q.Credential != "fixture-task" {
				return errors.New("wrong credential")
			}
			result = p.InitializeResult{Protocol: p.Version, Incarnation: "test", Features: p.Features}
		case "session/attach":
			result = p.AttachResult{Incarnation: "test", Mode: p.AttachSnapshot, Snapshot: &p.Snapshot{}}
		case p.ThreadRemindersMethod:
			var q p.ThreadRemindersParams
			if err := json.Unmarshal(req.Params, &q); err != nil {
				return err
			}
			s.mu.Lock()
			s.asked = append(s.asked, q)
			s.mu.Unlock()
			result = p.ThreadRemindersResult{Through: time.Unix(200, 0).UTC(), Fired: []p.ReminderFired{{Reminder: "r1",
				Due: time.Unix(100, 0).UTC(), Missed: 1, Outcome: p.ReminderRan, Turn: "turn-4", RecoveredAfter: 3},
				{Reminder: "r2", Due: time.Unix(150, 0).UTC(), Missed: 1, Outcome: p.ReminderLate, Turn: "turn-5", RunFailed: true,
					Reason: p.ReminderError, Repeats: 2}}}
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

func TestRemindersPrintsTheNoteAsJSON(t *testing.T) {
	peer := &remindersPeer{}
	socket, capability := remindersServe(t, peer)
	var out bytes.Buffer
	args := []string{"--core-socket", socket, "--capability-file", capability, "reminders", "--session", "t1", "--since", "2026-03-02T09:00:00Z"}
	if err := cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: &out, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	var got p.ThreadRemindersResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("output %q: %v", out.String(), err)
	}
	if len(got.Fired) != 2 || got.Fired[0].RecoveredAfter != 3 || !got.Fired[1].RunFailed || got.Fired[1].Repeats != 2 ||
		!strings.Contains(out.String(), `"run_failed":true`) || !got.Through.Equal(time.Unix(200, 0)) {
		t.Fatalf("printed %+v", got)
	}
	since := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	if len(peer.asked) != 1 || peer.asked[0].Thread != "t1" || peer.asked[0].Since == nil || !peer.asked[0].Since.Equal(since) {
		t.Fatalf("asked %+v", peer.asked)
	}
}

func TestRemindersRefusesBadInput(t *testing.T) {
	peer := &remindersPeer{}
	socket, capability := remindersServe(t, peer)
	run := func(args ...string) int {
		args = append([]string{"--core-socket", socket, "--capability-file", capability, "reminders"}, args...)
		return cli.ExitCode(cli.Run(bounded(t), args, cli.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}))
	}
	for _, args := range [][]string{{}, {"--session", ""}, {"--session", "t1", "--since", "yesterday"}, {"--session", "t1", "extra"}} {
		if code := run(args...); code != cli.ExitUsage {
			t.Errorf("%q exits %d, want %d", args, code, cli.ExitUsage)
		}
	}
	if len(peer.asked) != 0 {
		t.Fatalf("asked %+v", peer.asked)
	}
}
