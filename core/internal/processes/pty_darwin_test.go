package processes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
)

func TestPTYKernelSizeRawBytesAndIdempotenceOutliveObserver(t *testing.T) {
	for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(name, "test-filtered-value")
	}
	m := manager(t)
	listener := terminalListener(t)
	owner, request := terminalRequest(t, listener)
	ctx, detach := context.WithCancel(t.Context())
	record, err := m.Start(ctx, owner, request)
	detach()
	if err != nil {
		t.Fatal(err)
	}
	conn, decoder, ready := acceptTerminal(t, listener)
	if ready.Cols != 80 || ready.Rows != 24 || ready.PID != record.PID {
		t.Fatalf("actual initial tty size or child: %+v, record %+v", ready, record)
	}
	first := processes.Resize{RequestID: "first-size", Cols: 100, Rows: 30}
	receipt, err := m.Resize(t.Context(), record.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	terminalCommand(t, conn, terminalMessage{Command: "signal"})
	if reply := terminalReply(t, decoder); reply.Cols != 100 || reply.Rows != 30 {
		t.Fatalf("SIGWINCH did not carry the applied size: %+v", reply)
	}
	second := processes.Resize{RequestID: "second-size", Cols: 500, Rows: 200}
	if _, err := m.Resize(t.Context(), record.ID, second); err != nil {
		t.Fatal(err)
	}
	terminalCommand(t, conn, terminalMessage{Command: "signal"})
	if reply := terminalReply(t, decoder); reply.Cols != 500 || reply.Rows != 200 {
		t.Fatalf("maximum size did not reach kernel: %+v", reply)
	}
	again, err := m.Resize(t.Context(), record.ID, first)
	if err != nil || again != receipt {
		t.Fatalf("duplicate resize lost receipt: %+v %v", again, err)
	}
	terminalCommand(t, conn, terminalMessage{Command: "size"})
	if reply := terminalReply(t, decoder); reply.Cols != 500 || reply.Rows != 200 {
		t.Fatalf("old resize replayed: %+v", reply)
	}
	changed := first
	changed.Cols++
	if _, err := m.Resize(t.Context(), record.ID, changed); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("conflicting resize accepted: %v", err)
	}
	duplicateStart, err := m.Start(t.Context(), owner, request)
	if err != nil || duplicateStart.ID != record.ID || duplicateStart.Request.Cols != 80 ||
		duplicateStart.Request.Rows != 24 || duplicateStart.Cols != 500 || duplicateStart.Rows != 200 {
		t.Fatalf("initial request mutated by resize: %+v %v", duplicateStart, err)
	}
	for _, changed := range []processes.Start{
		{RequestID: request.RequestID, Argv: request.Argv, Timeout: request.Timeout, PTY: true, Cols: 81, Rows: 24},
		{RequestID: request.RequestID, Argv: request.Argv, Timeout: request.Timeout, PTY: true, Cols: 80, Rows: 25},
		{RequestID: request.RequestID, Argv: request.Argv, Timeout: request.Timeout},
	} {
		if _, err := m.Start(t.Context(), owner, changed); !errors.Is(err, processes.ErrConflict) {
			t.Fatalf("changed PTY start accepted: %v", err)
		}
	}
	if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "eof", EOF: true}); !errors.Is(err, processes.ErrInvalid) {
		t.Fatalf("PTY EOF destroyed output: %v", err)
	}
	raw := []byte{0, 0xff, 0xfe, 0x80, '\r', '\n', 4}
	input := processes.Input{RequestID: "raw", Data: raw}
	written, err := m.Write(t.Context(), record.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := m.Write(t.Context(), record.ID, input); err != nil || retry != written {
		t.Fatalf("input retry changed receipt: %+v %v", retry, err)
	}
	if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "raw", Data: []byte("changed")}); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("conflicting input accepted: %v", err)
	}
	end := []byte("END")
	if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "end", Data: end}); err != nil {
		t.Fatal(err)
	}
	expected := append(bytes.Clone(raw), end...)
	terminalCommand(t, conn, terminalMessage{Command: "echo", Count: len(expected)})
	if reply := terminalReply(t, decoder); !bytes.Equal(reply.Data, expected) {
		t.Fatalf("child received duplicate or changed raw bytes: %v", reply.Data)
	}
	terminalCommand(t, conn, terminalMessage{Command: "exit"})
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	expected = append(expected, 0xfe, 0, '\r', '\n')
	if view.Process.State != processes.Completed || !bytes.Equal(output(view), expected) {
		t.Fatalf("raw combined output or exit lost: %+v %v", view.Process, output(view))
	}
	for _, event := range view.Events {
		if event.Kind == "output" && event.Stream != "pty" {
			t.Fatalf("combined output mislabelled: %+v", event)
		}
	}
	a, _, err := m.Snapshot(record.ID, receipt.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := m.Snapshot(record.ID, receipt.Sequence)
	if err != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("PTY observer consumed cursor: %v", err)
	}
	if _, err := m.Resize(t.Context(), record.ID, processes.Resize{RequestID: "late", Cols: 1, Rows: 1}); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("dead PTY accepted resize: %v", err)
	}
}

func TestPTYCancellationClosesBlockedIOAndKillsProcessGroup(t *testing.T) {
	for _, how := range []string{"cancel", "core-context", "close", "leader-exit"} {
		t.Run(how, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m, err := processes.New(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			t.Cleanup(func() {
				if !closed {
					if err := m.Close(); err != nil {
						t.Error(err)
					}
				}
			})
			listener := terminalListener(t)
			owner, request := terminalRequest(t, listener)
			record, err := m.Start(t.Context(), owner, request)
			if err != nil {
				t.Fatal(err)
			}
			conn, decoder, _ := acceptTerminal(t, listener)
			terminalCommand(t, conn, terminalMessage{Command: "spawn"})
			descendantConn, descendant, _ := acceptTerminal(t, listener)
			if how == "leader-exit" {
				terminalCommand(t, descendantConn, terminalMessage{Command: "ignore-hup"})
				terminalReply(t, descendant)
			}
			if _, err := m.Write(t.Context(), record.ID, processes.Input{
				RequestID: "blocked", Data: bytes.Repeat([]byte{'x'}, 64<<10),
			}); err != nil {
				t.Fatal(err)
			}
			switch how {
			case "cancel":
				if err := m.Cancel(record.ID); err != nil {
					t.Fatal(err)
				}
			case "core-context":
				cancel()
			case "leader-exit":
				terminalCommand(t, conn, terminalMessage{Command: "exit"})
			case "close":
				done := make(chan error, 1)
				go func() { done <- m.Close() }()
				bounded, stop := context.WithTimeout(t.Context(), 5*time.Second)
				defer stop()
				select {
				case err := <-done:
					closed = true
					if err != nil {
						t.Fatal(err)
					}
				case <-bounded.Done():
					t.Fatal("manager close left PTY workers blocked")
				}
			}
			var terminal processes.Record
			if how == "close" {
				terminal, _, err = m.Status(record.ID)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				terminal = observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running }).Process
			}
			wantState := processes.Cancelled
			if how == "leader-exit" {
				wantState = processes.Completed
			}
			if terminal.State != wantState {
				t.Fatalf("process terminal state = %s, want %s: %+v", terminal.State, wantState, terminal)
			}
			for _, peer := range []*json.Decoder{decoder, descendant} {
				var reply terminalMessage
				if err := peer.Decode(&reply); !errors.Is(err, io.EOF) {
					t.Fatalf("process group member survived cancellation: %v", err)
				}
			}
		})
	}
}

func TestPTYOutputLimitDrainsBeforeSuccessfulExit(t *testing.T) {
	m := manager(t)
	listener := terminalListener(t)
	owner, request := terminalRequest(t, listener)
	record, err := m.Start(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	conn, decoder, _ := acceptTerminal(t, listener)
	terminalCommand(t, conn, terminalMessage{Command: "burst", Count: (1 << 20) + 4})
	if reply := terminalReply(t, decoder); reply.Count != (1<<20)+4 {
		t.Fatalf("helper did not finish writing the requested bytes: %+v", reply)
	}
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if view.Process.State != processes.Completed || view.Process.DroppedBytes != 4 ||
		!bytes.Equal(output(view), bytes.Repeat([]byte{0xff}, 1<<20)) {
		t.Fatalf("PTY drain/retention lost bytes: %+v retained=%d", view.Process, len(output(view)))
	}
}

func TestPTYLaunchFailureDoesNotClaimAnAppliedTerminal(t *testing.T) {
	m := manager(t)
	workspace := t.TempDir()
	_, err := m.Start(t.Context(), processes.Owner{RunID: "failed", Workspace: workspace}, processes.Start{
		RequestID: "missing", Argv: []string{filepath.Join(workspace, "missing-executable")},
		Timeout: 10, PTY: true, Cols: 80, Rows: 24,
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed exec claimed success: %v", err)
	}
	records := m.List()
	if len(records) != 1 || records[0].State != processes.Failed ||
		records[0].PID != 0 || records[0].Cols != 0 || records[0].Rows != 0 {
		t.Fatalf("failed launch claimed a live terminal: %+v", records)
	}
}
