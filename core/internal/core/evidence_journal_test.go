package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJournalReplaysUnknownEvidenceWithoutSchemaLoss(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.jsonl")
	record := `{"sequence":1,"run_id":"R1","kind":"future_evidence","time":"2026-11-07T00:00:00Z","native":{"number":9007199254740993,"unknown":[null,{"kept":true}]},"cursor":"opaque"}`
	if err := os.WriteFile(path, []byte(record+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	_, events, _, err := j.snapshot(0)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(events[0])
	if err != nil || string(raw) != record {
		t.Fatalf("unknown durable payload changed: %s %v", raw, err)
	}
}

func TestEvidenceLimitLeavesRoomBeforeACommandStarts(t *testing.T) {
	j, err := openJournal(filepath.Join(t.TempDir(), "run.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	j.evidenceBytes = (32 << 20) - (8 << 20)
	j.mu.Lock()
	_, err = j.appendReservedLocked(Event{Kind: "command_started"}, 8<<20)
	j.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "storage limit") {
		t.Fatalf("command admitted without space for its end receipt: %v", err)
	}
	if _, events, _, err := j.snapshot(0); err != nil || len(events) != 0 {
		t.Fatal("rejected command start became durable")
	}
}
