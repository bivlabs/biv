package memory_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestControlExclusionsSurviveErasureRestartAndSnapshotMutation(t *testing.T) {
	memory.WithSQLLog(t, checkControlExclusionsSurviveErasureRestartAndSnapshotMutation)
}

func checkControlExclusionsSurviveErasureRestartAndSnapshotMutation(t *testing.T, backend *memory.TestLog) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	note, err := store.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "note"},
		RequestID: "note", Content: "A record to erase."}, memory.Origin{Kind: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	key := memory.ControlKey{Workspace: t.TempDir(), SessionID: "session"}
	off := memory.ControlRecord{Version: 1, Change: memory.ControlChange{ControlKey: key, RequestID: "off", Mode: memory.MemoryOff},
		MemoryScope: "all", Cutoffs: []memory.SourceCutoff{{RunID: "run", Through: 5}},
		Inputs: []memory.ExcludedInput{{RequestID: "queued", SHA256: strings.Repeat("a", 64)}}}
	receipt, err := store.ApplyControl(t.Context(), off)
	if err != nil || receipt.Revision != 2 {
		t.Fatalf("control did not share the ledger sequence: %+v %v", receipt, err)
	}
	off.Cutoffs[0].Through = 999
	if _, err := store.Erase(t.Context(), memory.EraseRequest{Keys: []memory.Key{note.Key},
		RequestID: "erase", Origin: memory.Origin{Kind: "owner"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Control(key)
	if err != nil || !reflect.DeepEqual(snapshot.Receipt, receipt) || len(snapshot.Cutoffs) != 1 ||
		snapshot.Cutoffs[0].Through != 5 || len(snapshot.Inputs) != 1 || snapshot.Inputs[0].RequestID != "queued" {
		t.Fatalf("erasure/restart lost or aliased exclusion: %+v %v", snapshot, err)
	}
	snapshot.Cutoffs[0].Through = 1
	snapshot.Inputs[0].RequestID = "changed"
	records, err := store.Records()
	if err != nil {
		t.Fatal(err)
	}
	records[1].Control.Change.Mode = memory.MemoryOn
	records[1].Control.Cutoffs[0].Through = 1
	again, err := store.Control(key)
	if err != nil || again.Receipt.Mode != memory.MemoryOff || again.Cutoffs[0].Through != 5 ||
		again.Inputs[0].RequestID != "queued" {
		t.Fatalf("public records mutated stored policy: %+v %v", again, err)
	}
	query, err := store.Search(memory.Query{Scope: "all", Workspace: key.Workspace})
	if err != nil || len(query.Entries) != 0 {
		t.Fatalf("control appeared as a memory note: %+v %v", query, err)
	}
	on := memory.ControlRecord{Version: 1, Change: memory.ControlChange{ControlKey: key, RequestID: "on",
		ExpectedRevision: receipt.Revision, Mode: memory.MemoryOn}, MemoryScope: "all"}
	if _, err := store.ApplyControl(t.Context(), on); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("on discarded permanent exclusions: %v", err)
	}
	on.Cutoffs, on.Inputs = again.Cutoffs, again.Inputs
	enabled, err := store.ApplyControl(t.Context(), on)
	if err != nil || enabled.Mode != memory.MemoryOn || enabled.Revision != 4 {
		t.Fatalf("re-enable with retained sources failed: %+v %v", enabled, err)
	}
	replay, found, err := store.ControlReceipt(off.Change)
	if err != nil || !found || !reflect.DeepEqual(replay, receipt) {
		t.Fatalf("original receipt was lost: %+v %v %v", replay, found, err)
	}
}

func TestCommittedControlCorruptionIsRejectedWithoutChangingLedger(t *testing.T) {
	memory.WithSQLLog(t, checkCommittedControlCorruptionIsRejectedWithoutChangingLedger)
}

func checkCommittedControlCorruptionIsRejectedWithoutChangingLedger(t *testing.T, backend *memory.TestLog) {
	for _, mutation := range []string{"mixed-note", "version", "mode", "revision", "cutoff", "input"} {
		t.Run(mutation, func(t *testing.T) {
			control := memory.ControlRecord{Version: 1, Change: memory.ControlChange{
				ControlKey: memory.ControlKey{Workspace: t.TempDir(), SessionID: "session"},
				RequestID:  "off", Mode: memory.MemoryOff}, MemoryScope: "workspace"}
			record := map[string]any{"revision": 1, "time": time.Now().UTC()}
			switch mutation {
			case "mixed-note":
				record["change"] = memory.Change{Key: memory.Key{Scope: "user", ID: "note"}, RequestID: "note", Content: "text"}
				record["origin"] = memory.Origin{Kind: "operator"}
			case "version":
				control.Version = 2
			case "mode":
				control.Change.Mode = "unexpected"
			case "revision":
				control.Change.ExpectedRevision = 8
			case "cutoff":
				control.Cutoffs = []memory.SourceCutoff{{RunID: "run", Through: 0}}
			case "input":
				control.Inputs = []memory.ExcludedInput{{RequestID: "input", SHA256: "untrusted"}}
			}
			record["control"] = control
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, '\n')
			path := filepath.Join(t.TempDir(), "memory.jsonl")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			store, err := backend.Open(t, path)
			if err == nil {
				if closeErr := store.Close(); closeErr != nil {
					t.Error(closeErr)
				}
				t.Fatal("committed control corruption was accepted")
			}
			after, readErr := backend.Read(t, path)
			if readErr != nil || !bytes.Equal(after, data) {
				t.Fatalf("rejected committed control was rewritten: %v", readErr)
			}
		})
	}
}
