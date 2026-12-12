package processes

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func indexedProcess(t *testing.T, events ...Event) (*Manager, *session) {
	t.Helper()
	directory := t.TempDir()
	record := Record{ID: "indexed", State: Completed,
		Owner:   Owner{RunID: "run", Workspace: t.TempDir()},
		Request: Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10, PTY: true, Cols: 80, Rows: 24}}
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	if err := encoder.Encode(Event{Sequence: 1, Kind: "state", Process: &record}); err != nil {
		t.Fatal(err)
	}
	for i, event := range events {
		event.Sequence = uint64(i + 2)
		event.ProcessID = record.ID
		if err := encoder.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(directory, record.ID+".jsonl"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	p, err := m.find(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m, p
}

func TestProcessEventBatchPreservesBoundsAndWholeRecords(t *testing.T) {
	for _, test := range []struct {
		name               string
		count, size, first int
	}{
		{"record-count", 130, 0, 128},
		{"byte-target", 3, 400 << 10, 1},
		{"oversized-first", 2, 1 << 20, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			events := make([]Event, test.count)
			for i := range events {
				events[i] = Event{Kind: "future", Data: bytes.Repeat([]byte{0xff}, test.size)}
			}
			m, p := indexedProcess(t, events...)
			view, changed, err := m.EventBatch(p.record.ID, 1)
			if err != nil || len(view.Events) != test.first || view.Process.Sequence != uint64(test.count+1) {
				t.Fatalf("bounded batch = %d events, head %d, error %v", len(view.Events), view.Process.Sequence, err)
			}
			for _, event := range view.Events {
				if len(event.Data) != test.size {
					t.Fatalf("batch split a record: %d bytes", len(event.Data))
				}
			}
			cursor := uint64(1)
			total := 0
			for cursor < view.Process.Sequence {
				batch, nextChanged, err := m.EventBatch(p.record.ID, cursor)
				if err != nil || len(batch.Events) == 0 || nextChanged != changed {
					t.Fatalf("terminal batch lost suffix: %+v %v", batch, err)
				}
				for _, event := range batch.Events {
					cursor++
					if event.Sequence != cursor {
						t.Fatalf("batch cursor skipped record %d: %+v", cursor, event)
					}
					total++
				}
			}
			if total != test.count {
				t.Fatalf("terminal batch delivered %d records, want %d", total, test.count)
			}
			full, _, err := m.Snapshot(p.record.ID, 1)
			if err != nil || len(full.Events) != test.count {
				t.Fatalf("full suffix was bounded: %d %v", len(full.Events), err)
			}
			for _, read := range []func(string, uint64) (View, <-chan struct{}, error){m.Snapshot, m.EventBatch} {
				empty, _, err := read(p.record.ID, cursor)
				if err != nil || len(empty.Events) != 0 {
					t.Fatalf("head cursor = %+v, %v", empty, err)
				}
				if _, _, err := read(p.record.ID, cursor+1); !errors.Is(err, ErrInvalid) {
					t.Fatalf("future cursor = %v, want ErrInvalid", err)
				}
			}
		})
	}
}

func TestProcessStorageReadFailureCannotLoseReceiptsOrReplayEffects(t *testing.T) {
	input := Input{RequestID: "input", Data: []byte("ordinary")}
	resize := Resize{RequestID: "resize", Cols: 100, Rows: 30}
	secret := SecretReceipt{RequestID: "secret", PromptID: "prompt", Sequence: 1, SHA256: string(bytes.Repeat([]byte("a"), 64)), State: "attempted"}
	m, p := indexedProcess(t,
		Event{Kind: "input_queued", Input: &input},
		Event{Kind: "resize_queued", Resize: &resize},
		Event{Kind: "secret_input", Secret: &secret})
	before, changed, err := m.Status(p.record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.file.Truncate(0); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func(string, uint64) (View, <-chan struct{}, error){m.Snapshot, m.EventBatch} {
		if _, _, err := read(p.record.ID, 0); !errors.Is(err, io.EOF) {
			t.Fatalf("unreadable history became empty history: %v", err)
		}
	}
	if _, err := m.Write(t.Context(), before.ID, input); !errors.Is(err, io.EOF) {
		t.Fatalf("unreadable input receipt became permission to replay: %v", err)
	}
	if _, err := m.Resize(t.Context(), before.ID, resize); !errors.Is(err, io.EOF) {
		t.Fatalf("unreadable resize receipt became permission to replay: %v", err)
	}
	if _, err := m.SecretReceipt(before.ID, secret.RequestID); !errors.Is(err, io.EOF) {
		t.Fatalf("unreadable secret receipt became missing: %v", err)
	}
	transfer := SecretInput{RequestID: secret.RequestID, PromptID: secret.PromptID, Sequence: secret.Sequence,
		SHA256: secret.SHA256, Data: []byte("never-replayed")}
	if _, err := m.SendSecret(t.Context(), before.ID, transfer); !errors.Is(err, io.EOF) {
		t.Fatalf("unreadable secret attempt became permission to replay: %v", err)
	}
	if !bytes.Equal(transfer.Data, make([]byte, len(transfer.Data))) {
		t.Fatal("failed receipt read retained secret transfer bytes")
	}
	after, nextChanged, err := m.Status(before.ID)
	if err != nil || after.ID != before.ID || after.Sequence != before.Sequence || after.State != before.State || changed != nextChanged {
		t.Fatalf("status required payload reads or read failure mutated state: %+v %v", after, err)
	}
	again, err := m.Start(t.Context(), before.Owner, before.Request)
	if err != nil || again.ID != before.ID || len(m.List()) != 1 {
		t.Fatalf("accepted start index replayed after storage failure: %+v %v", again, err)
	}
}
