package processes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
)

func manager(t *testing.T) *processes.Manager {
	t.Helper()
	m, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

func observe(t *testing.T, m *processes.Manager, id string, ready func(processes.View) bool) processes.View {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		view, changed, err := m.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if ready(view) {
			return view
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("process did not reach the expected event")
		}
	}
}

func output(view processes.View) []byte {
	var data []byte
	for _, event := range view.Events {
		if event.Kind == "output" {
			data = append(data, event.Data...)
		}
	}
	return data
}

func TestProcessOutlivesCallerAndKeepsIndependentCursorsAndInputReceipts(t *testing.T) {
	m := manager(t)
	ctx, cancel := context.WithCancel(t.Context())
	owner := processes.Owner{RunID: "run", SessionID: "session", Workspace: t.TempDir()}
	request := processes.Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10}
	record, err := m.Start(ctx, owner, request)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.Start(t.Context(), owner, request)
	if err != nil || again.ID != record.ID || len(m.List()) != 1 {
		t.Fatalf("duplicate start spawned a second process: %+v %v", again, err)
	}
	first := processes.Input{RequestID: "first", Data: []byte{0, 1, 255, '\n'}}
	receipt, err := m.Write(t.Context(), record.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := m.Write(t.Context(), record.ID, first)
	if err != nil || repeated != receipt {
		t.Fatalf("input receipt changed: %+v %v", repeated, err)
	}
	if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "first", Data: []byte("changed")}); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("changed stdin duplicate accepted: %v", err)
	}
	if _, err := m.Write(t.Context(), record.ID, processes.Input{RequestID: "last", Data: []byte("end"), EOF: true}); err != nil {
		t.Fatal(err)
	}
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if view.Process.State != processes.Completed || view.Process.ExitCode == nil || *view.Process.ExitCode != 0 ||
		!bytes.Equal(output(view), append(first.Data, []byte("end")...)) {
		t.Fatalf("actual byte stream or exit lost: %+v %v", view.Process, output(view))
	}
	a, _, err := m.Snapshot(record.ID, receipt.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := m.Snapshot(record.ID, receipt.Sequence)
	if err != nil || !reflect.DeepEqual(a.Events, b.Events) {
		t.Fatalf("one observer consumed another's cursor: %v", err)
	}
}

func TestProcessFailureAndRunCancellationRemainTerminalFailures(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "nonzero exit", true: "run cancellation"}[cancelled], func(t *testing.T) {
			m := manager(t)
			script := "printf failure >&2; exit 7"
			if cancelled {
				script = "printf READY; cat; printf END"
			}
			owner := processes.Owner{RunID: "owner", SessionID: "session", Workspace: t.TempDir()}
			record, err := m.Start(t.Context(), owner, processes.Start{RequestID: "start", Argv: []string{"/bin/sh", "-c", script}, Timeout: 10})
			if err != nil {
				t.Fatal(err)
			}
			if cancelled {
				observe(t, m, record.ID, func(v processes.View) bool { return bytes.Contains(output(v), []byte("READY")) })
				m.CancelRun(owner.RunID)
			}
			view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
			if cancelled && view.Process.State != processes.Cancelled ||
				!cancelled && (view.Process.State != processes.Failed || view.Process.ExitCode == nil || *view.Process.ExitCode != 7) {
				t.Fatalf("process failure became success: %+v", view.Process)
			}
			if cancelled {
				_, err := m.Start(t.Context(), owner, processes.Start{RequestID: "late", Argv: []string{"/bin/cat"}, Timeout: 10})
				if !errors.Is(err, processes.ErrConflict) {
					t.Fatalf("cancel/start race could launch fresh work: %v", err)
				}
			}
		})
	}
}

func TestRestartMarksProcessAndPendingInputInterruptedWithoutReplay(t *testing.T) {
	directory := t.TempDir()
	record := processes.Record{ID: "previous", State: processes.Running,
		Owner:   processes.Owner{RunID: "run", SessionID: "session", Workspace: t.TempDir()},
		Request: processes.Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10}}
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	for _, event := range []processes.Event{
		{Sequence: 1, ProcessID: record.ID, Kind: "state", Process: &record},
		{Sequence: 2, ProcessID: record.ID, Kind: "input_queued", Input: &processes.Input{RequestID: "unknown", Data: []byte("not replayed")}},
	} {
		if err := encoder.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	data.WriteString(`{"sequence":3`)
	if err := os.WriteFile(filepath.Join(directory, record.ID+".jsonl"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := processes.New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	view, _, err := m.Snapshot(record.ID, 0)
	if err != nil || view.Process.State != processes.Interrupted || view.Process.PID != 0 || len(view.Events) != 3 {
		t.Fatalf("restart replayed or hid incomplete process state: %+v %v", view, err)
	}
}
