package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJournalStorageBatchesRetainOversizedUnknownRecordsAndFullSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "R1.jsonl")
	run := Run{ID: "R1", State: Completed, Request: Request{RequestID: "fixture"}}
	first, err := json.Marshal(Event{Sequence: 1, RunID: run.ID, Kind: "state", Run: &run})
	if err != nil {
		t.Fatal(err)
	}
	originals := [][]byte{first}
	large := fmt.Sprintf(`{"sequence":2,"run_id":"R1","kind":"future","native":{"number":9007199254740993,"text":%q}}`,
		strings.Repeat("x", (1<<20)+64))
	originals = append(originals, []byte(large))
	for sequence := 3; sequence <= 300; sequence++ {
		originals = append(originals, []byte(fmt.Sprintf(
			`{"sequence":%d,"run_id":"R1","kind":"future","opaque":[null,{"preserved":true}]}`, sequence)))
	}
	content := append(bytes.Join(originals, []byte{'\n'}), '\n')
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	engine := &Engine{runs: map[RunID]*activeRun{run.ID: {journal: j}}}
	cursor := uint64(0)
	for cursor < uint64(len(originals)) {
		head, events, _, err := engine.EventBatch(run.ID, cursor)
		if err != nil || len(events) == 0 || len(events) > 128 || head.Sequence != 300 {
			t.Fatalf("batch failed at %d: %d, %+v, %v", cursor, len(events), head, err)
		}
		rawBytes := 0
		for _, event := range events {
			cursor++
			raw, err := json.Marshal(event)
			if err != nil || event.Sequence != cursor || !bytes.Equal(raw, originals[cursor-1]) {
				t.Fatalf("record %d changed: %v", cursor, err)
			}
			rawBytes += len(raw)
		}
		if rawBytes > 1<<20 && len(events) != 1 {
			t.Fatal("oversized record was combined with other records")
		}
	}
	_, all, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || len(all) != len(originals) {
		t.Fatalf("full snapshot was truncated: %d, %v", len(all), err)
	}
	_, empty, _, err := engine.Snapshot(run.ID, 999)
	if err != nil || len(empty) != 0 {
		t.Fatalf("legacy core cursor behavior changed: %d, %v", len(empty), err)
	}
	if _, _, err := engine.Event(run.ID, 301); !errors.Is(err, ErrInvalid) {
		t.Fatalf("out-of-range event: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, content) {
		t.Fatalf("observation rewrote the journal: %v", err)
	}
	if err := j.append(Event{Kind: "future", Text: "after reads"}); err != nil {
		t.Fatal(err)
	}
	_, appended, err := engine.Event(run.ID, 301)
	if err != nil || appended.Text != "after reads" {
		t.Fatalf("append offset moved during reads: %+v, %v", appended, err)
	}
}

func TestJournalStorageReadFailureDoesNotBecomeEmptyHistory(t *testing.T) {
	path, _ := journalCostFixture(t, 4)
	j, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	engine := &Engine{runs: map[RunID]*activeRun{"cost-run": {journal: j}}}
	if err := j.file.Truncate(0); err != nil {
		t.Fatal(err)
	}
	run, _, err := engine.Status("cost-run")
	if err != nil || run.Sequence != 5 || len(engine.List()) != 1 {
		t.Fatalf("state query loaded original payloads: %+v, %v", run, err)
	}
	if _, _, err := engine.Event(run.ID, 2); err == nil {
		t.Fatal("unreadable original event reported success")
	}
	if _, events, _, err := engine.Snapshot(run.ID, 0); err == nil || len(events) != 0 {
		t.Fatalf("full read hid a storage failure: %d, %v", len(events), err)
	}
	if _, events, _, err := engine.EventBatch(run.ID, 0); err == nil || len(events) != 0 {
		t.Fatalf("batch read hid a storage failure: %d, %v", len(events), err)
	}
	if _, err := replayHistory([]historyRun{{run: run, journal: j, through: run.Sequence}}, false); err == nil {
		t.Fatal("unreadable history became an empty usable context")
	}
}

func TestJournalStorageFailedAppendDoesNotPublishReceiptOrSequence(t *testing.T) {
	j, err := openJournal(filepath.Join(t.TempDir(), "R1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	run := Run{ID: "R1", State: Running}
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	before, changed := j.state()
	if err := j.file.Close(); err != nil {
		t.Fatal(err)
	}
	j.mu.Lock()
	receipt, err := j.appendLocked(Event{Kind: "future", Text: "unacknowledged"})
	count := j.log.Count()
	j.mu.Unlock()
	if err == nil || receipt.Sequence != 0 || count != before.Sequence {
		t.Fatalf("failed append published a receipt: %+v, %d, %v", receipt, count, err)
	}
	after, _ := j.state()
	if after.Sequence != before.Sequence || after.State != Failed {
		t.Fatalf("failed append advanced durable state: %+v", after)
	}
	select {
	case <-changed:
	default:
		t.Fatal("storage failure did not wake observers")
	}
}
