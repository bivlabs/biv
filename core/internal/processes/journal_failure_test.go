package processes

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProcessSyncFailureDoesNotPublishAcceptedState(t *testing.T) {
	p, err := openSession(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.file.Close(); err != nil {
			t.Error(err)
		}
	})
	record := Record{ID: "uncommitted", State: Running}
	err = p.appendLocked(Event{Kind: "state", Process: &record})
	if err == nil || !strings.Contains(err.Error(), "sync record") {
		t.Fatalf("successful Write bypassed failed Sync: %v", err)
	}
	if p.log.Count() != 0 || p.record.ID != "" || p.record.Sequence != 0 || p.record.State != Failed {
		t.Fatalf("failed Sync published acceptance: count=%d record=%+v", p.log.Count(), p.record)
	}
}

func TestProcessAppendFailureDoesNotPublishReceiptIndexesOrCounters(t *testing.T) {
	p, err := openSession(filepath.Join(t.TempDir(), "failure.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	record := Record{ID: "failure", State: Running}
	if err := p.appendLocked(Event{Kind: "state", Process: &record}); err != nil {
		t.Fatal(err)
	}
	changed := p.changed
	if err := p.file.Close(); err != nil {
		t.Fatal(err)
	}
	input := Input{RequestID: "input", Data: []byte("not-committed")}
	resize := Resize{RequestID: "resize", Cols: 80, Rows: 24}
	secret := SecretReceipt{RequestID: "secret", State: "attempted"}
	event := Event{Kind: "input_queued", Data: []byte("output"), Input: &input, Resize: &resize, Secret: &secret}
	if _, err := p.appendEventLocked(event); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("wrapper did not use its borrowed file: %v", err)
	}
	if p.log.Count() != 1 || p.record.Sequence != 1 || p.record.State != Failed ||
		p.outputBytes != 0 || p.index.inputBytes != 0 || len(p.index.inputs) != 0 ||
		len(p.index.resizes) != 0 || len(p.index.secrets) != 0 {
		t.Fatalf("failed write published state: record=%+v count=%d index=%+v", p.record, p.log.Count(), p.index)
	}
	select {
	case <-changed:
	default:
		t.Fatal("journal failure did not wake existing observers")
	}
	if _, err := (outputWriter{p, "pty"}).Write([]byte("Password: ")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("failed log resumed appending: %v", err)
	}
	if _, tail := p.promptOutput(); len(tail) != 0 || p.index.promptOutput != 0 || p.outputBytes != 0 {
		t.Fatalf("failed output published a private prompt: %q", tail)
	}
}

func TestProcessDroppedOutputPreservesLiveCountsAndCommittedReceipts(t *testing.T) {
	p, err := openSession(filepath.Join(t.TempDir(), "output.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.file.Close(); err != nil {
			t.Error(err)
		}
	})
	record := Record{ID: "output", State: Running}
	if err := p.appendLocked(Event{Kind: "state", Process: &record}); err != nil {
		t.Fatal(err)
	}
	writer := outputWriter{p, "stdout"}
	if _, err := writer.Write(bytes.Repeat([]byte("x"), (1<<20)+1)); err != nil {
		t.Fatal(err)
	}
	if p.record.DroppedBytes != 1 {
		t.Fatalf("first truncation was not published after commit: %+v", p.record)
	}
	if _, err := writer.Write([]byte("more")); err != nil {
		t.Fatal(err)
	}
	if p.record.DroppedBytes != 1 {
		t.Fatal("uncommitted discarded bytes changed the committed projection")
	}
	current, _ := p.state()
	if current.DroppedBytes != 5 {
		t.Fatal("live dropped-byte count lagged until the next state receipt")
	}
	live, _, err := p.snapshot(0)
	if err != nil || live.Process.DroppedBytes != 5 ||
		live.Events[len(live.Events)-1].Process.DroppedBytes != 1 {
		t.Fatalf("live count and original receipt were not kept distinct: %+v %v", live.Process, err)
	}
	p.finish(0, nil, nil)
	if p.record.DroppedBytes != 5 || p.record.State != Completed {
		t.Fatalf("terminal state lost discarded bytes: %+v", p.record)
	}
	view, _, err := p.snapshot(0)
	if err != nil || view.Events[len(view.Events)-1].Process.DroppedBytes != 5 {
		t.Fatalf("discarded bytes were not durable: %+v %v", view.Process, err)
	}
}
