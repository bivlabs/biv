package memory_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestCommittedApplicabilityCorruptionIsRejectedWithoutRewriting(t *testing.T) {
	memory.WithSQLLog(t, checkCommittedApplicabilityCorruptionIsRejectedWithoutRewriting)
}

func checkCommittedApplicabilityCorruptionIsRejectedWithoutRewriting(t *testing.T, backend *memory.TestLog) {
	for _, mutation := range []string{"mixed-note", "mixed-control", "redacted", "unknown", "null",
		"duplicate-key", "version", "scope", "action", "basis", "future-note", "source-span", "source-quote",
		"hash", "cas", "duplicate-receipt", "extra-source-field"} {
		t.Run(mutation, func(t *testing.T) {
			f := newApplicabilityLedger(t, backend)
			first, err := f.store.ApplyApplicability(t.Context(), f.change)
			if err != nil {
				t.Fatal(err)
			}
			next := f.change
			next.RequestID, next.ExpectedRevision = "next", first.Revision
			record := memory.Record{Revision: first.Revision + 1, Time: time.Now().UTC(), Applicability: &next}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			application := doc["applicability"].(map[string]any)
			evidence := application["evidence"].([]any)[0].(map[string]any)
			source := evidence["sources"].([]any)[0].(map[string]any)
			switch mutation {
			case "mixed-note":
				doc["change"], doc["origin"] = map[string]any{}, map[string]any{}
			case "mixed-control":
				doc["control"] = memory.ControlRecord{Version: 1, Change: memory.ControlChange{
					ControlKey: memory.ControlKey{Workspace: f.note.Workspace, SessionID: "session"},
					RequestID:  "off", Mode: memory.MemoryOff}, MemoryScope: "all"}
			case "redacted":
				doc["redacted"] = map[string]any{}
			case "unknown":
				application["token"] = "a-preview-token-must-not-be-stored"
			case "null":
				doc["applicability"] = nil
			case "version":
				application["version"] = 2
			case "scope":
				application["scope"] = "workspace"
			case "action":
				application["action"] = "activate"
			case "basis":
				application["basis"] = "two_projects"
			case "future-note":
				evidence["note_revision"] = record.Revision + 1
			case "source-span":
				source["start"] = source["end"]
			case "source-quote":
				source["quote"] = f.note.Metadata.Sources[0].Quote
			case "hash":
				source["quote_sha256"] = "not-a-digest"
			case "cas":
				application["expected_revision"] = record.Revision + 1
			case "duplicate-receipt":
				application["request_id"] = f.change.RequestID
			case "extra-source-field":
				source["approved"] = true
			}
			data, err = json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if mutation == "duplicate-key" {
				data = bytes.Replace(data, []byte(`"version":1`), []byte(`"version":1,"version":1`), 1)
			}
			if err := f.store.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := backend.Read(t, f.path)
			if err != nil {
				t.Fatal(err)
			}
			before = append(before, append(data, '\n')...)
			if err := backend.Corrupt(t, f.path, data); err != nil {
				t.Fatal(err)
			}
			store, err := backend.Open(t, f.path)
			if err == nil {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
				t.Fatal("committed applicability corruption was accepted")
			}
			after, err := backend.Read(t, f.path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("committed corruption was silently rewritten: %v", err)
			}
		})
	}
}

func TestApplicabilityPartialTailKeepsTheLastCommittedDecision(t *testing.T) {
	backend := &memory.TestLog{}
	f := newApplicabilityLedger(t, backend)
	first, err := f.store.ApplyApplicability(t.Context(), f.change)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := backend.Read(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	tail := fmt.Sprintf(`{"revision":%d,"applicability":`, first.Revision+1)
	if err := os.WriteFile(f.path, append(bytes.Clone(before), tail...), 0600); err != nil {
		t.Fatal(err)
	}
	f.store, err = (&memory.TestLog{}).Open(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	got, found, err := f.store.ApplicabilityReceipt(f.change.RequestID)
	if err != nil || !found || got.Revision != first.Revision || got.Applicability.Action != "declare" {
		t.Fatalf("partial tail lost the committed receipt: %+v %v", got, err)
	}
	after, err := os.ReadFile(f.path)
	if err != nil || !bytes.Equal(append(bytes.Clone(before), tail...), after) {
		t.Fatalf("recovery changed more than the incomplete tail: %v", err)
	}
}

func TestApplicabilityWithdrawalCannotReplaceTheApprovedBasis(t *testing.T) {
	memory.WithSQLLog(t, checkApplicabilityWithdrawalCannotReplaceTheApprovedBasis)
}

func checkApplicabilityWithdrawalCannotReplaceTheApprovedBasis(t *testing.T, backend *memory.TestLog) {
	for _, field := range []string{"source", "expiry"} {
		t.Run(field, func(t *testing.T) {
			f := newApplicabilityLedger(t, backend)
			first, err := f.store.ApplyApplicability(t.Context(), f.change)
			if err != nil {
				t.Fatal(err)
			}
			withdraw := f.change
			withdraw.Action, withdraw.RequestID, withdraw.ExpectedRevision = "withdraw", "withdraw", first.Revision
			withdraw.RequestDigest = strings.Repeat("b", 64)
			switch field {
			case "source":
				withdraw.Evidence[0].Sources[0].SHA256 = strings.Repeat("c", 64)
			case "expiry":
				at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
				withdraw.ExpiresAt = &at
			}
			if _, err := f.store.ApplyApplicability(t.Context(), withdraw); !errors.Is(err, memory.ErrConflict) {
				t.Fatalf("withdrawal silently replaced the approved %s: %v", field, err)
			}
			snapshot, err := f.store.ApplicabilitySnapshot()
			if err != nil || snapshot.Revision != first.Revision || snapshot.Decisions[0].Applicability.Action != "declare" {
				t.Fatalf("rejected withdrawal changed current state: %+v %v", snapshot, err)
			}
		})
	}
}
