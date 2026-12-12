package processes_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

func TestTerminalSizeValidationRejectsInvalidAndPipeRequests(t *testing.T) {
	m := manager(t)
	owner := processes.Owner{RunID: "sizes", Workspace: t.TempDir()}
	for _, size := range []struct {
		pty        bool
		cols, rows int
	}{
		{true, 0, 24}, {true, 80, 0}, {true, -1, 24}, {true, 80, -1},
		{true, 501, 24}, {true, 80, 201}, {false, 80, 0}, {false, 0, 24},
	} {
		_, err := m.Start(t.Context(), owner, processes.Start{
			RequestID: "invalid", Argv: []string{"/bin/cat"}, Timeout: 10,
			PTY: size.pty, Cols: size.cols, Rows: size.rows,
		})
		if !errors.Is(err, processes.ErrInvalid) {
			t.Fatalf("invalid dimensions %+v accepted: %v", size, err)
		}
		if size.pty {
			_, err = m.Resize(t.Context(), "absent", processes.Resize{RequestID: "size", Cols: size.cols, Rows: size.rows})
			if !errors.Is(err, processes.ErrInvalid) {
				t.Fatalf("invalid resize dimensions %+v accepted: %v", size, err)
			}
		}
	}
	if len(m.List()) != 0 {
		t.Fatal("invalid start created durable process")
	}
	record, err := m.Start(t.Context(), owner, processes.Start{
		RequestID: "pipe", Argv: []string{"/bin/cat"}, Timeout: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resize(t.Context(), record.ID, processes.Resize{
		RequestID: "size", Cols: 80, Rows: 24,
	}); !errors.Is(err, processes.ErrInvalid) {
		t.Fatalf("pipe claimed resize success: %v", err)
	}
	view, _, err := m.Snapshot(record.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range view.Events {
		if event.Resize != nil {
			t.Fatal("rejected resize created an effect")
		}
	}
}

func TestRestartRetainsPTYBytesAndSizesWithoutReplayingUnknownEffects(t *testing.T) {
	directory := t.TempDir()
	record := processes.Record{ID: "previous-pty", State: processes.Running,
		Owner: processes.Owner{RunID: "run", Workspace: t.TempDir()},
		Request: processes.Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10,
			PTY: true, Cols: 80, Rows: 24}, Cols: 80, Rows: 24}
	applied := processes.Resize{RequestID: "applied", Cols: 100, Rows: 30}
	unknown := processes.Resize{RequestID: "unknown", Cols: 120, Rows: 40}
	input := processes.Input{RequestID: "input", Data: []byte{0, 0xff, 0xfe}}
	resized := record
	resized.Cols, resized.Rows = 100, 30
	events := []processes.Event{
		{Sequence: 1, ProcessID: record.ID, Kind: "state", Process: &record},
		{Sequence: 2, ProcessID: record.ID, Kind: "resize_queued", Resize: &applied},
		{Sequence: 3, ProcessID: record.ID, Kind: "resized", Resize: &applied, Process: &resized},
		{Sequence: 4, ProcessID: record.ID, Kind: "output", Stream: "pty", Data: []byte{0xff, 0, '\r'}},
		{Sequence: 5, ProcessID: record.ID, Kind: "input_queued", Input: &input},
		{Sequence: 6, ProcessID: record.ID, Kind: "resize_queued", Resize: &unknown},
	}
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	for _, event := range events {
		if err := encoder.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(directory, record.ID+".jsonl"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := processes.New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	if receipt, err := m.Resize(t.Context(), record.ID, applied); err != nil || receipt.Sequence != 2 {
		t.Fatalf("persisted resize receipt lost: %+v %v", receipt, err)
	}
	if receipt, err := m.Resize(t.Context(), record.ID, unknown); !errors.Is(err, processes.ErrConflict) || receipt.Sequence != 6 {
		t.Fatalf("unknown resize falsely succeeded or lost receipt: %+v %v", receipt, err)
	}
	if receipt, err := m.Write(t.Context(), record.ID, input); err != nil || receipt.Sequence != 5 {
		t.Fatalf("persisted input receipt lost: %+v %v", receipt, err)
	}
	if _, err := m.Resize(t.Context(), record.ID, processes.Resize{RequestID: "fresh", Cols: 80, Rows: 24}); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("restarted process accepted a new resize: %v", err)
	}
	view, _, err := m.Snapshot(record.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if view.Process.State != processes.Interrupted || view.Process.PID != 0 || len(view.Events) != 7 ||
		view.Process.Cols != 100 || view.Process.Rows != 30 ||
		view.Process.Request.Cols != 80 || view.Process.Request.Rows != 24 ||
		!bytes.Equal(output(view), []byte{0xff, 0, '\r'}) {
		t.Fatalf("restart lost bytes/dimensions or replayed effects: %+v", view)
	}
}
