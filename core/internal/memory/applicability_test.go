package memory_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

type applicabilityLedger struct {
	store  *memory.Store
	path   string
	note   memory.Entry
	change memory.ApplicabilityRecord
}

func newApplicabilityLedger(t *testing.T, backend *memory.TestLog) *applicabilityLedger {
	t.Helper()
	f := &applicabilityLedger{path: filepath.Join(t.TempDir(), "memory.jsonl")}
	var err error
	f.store, err = backend.Open(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.store.Close(); err != nil {
			t.Error(err)
		}
	})
	workspace := t.TempDir()
	change := typedChange(t, workspace, "preference-replies", "preference",
		"The project prefers concise replies.", "Keep the replies concise.")
	change.Metadata.Sources[0].Workspace = workspace
	f.note, err = f.store.Apply(t.Context(), change, memory.Origin{Kind: "memory_policy", RunID: "extract"})
	if err != nil {
		t.Fatal(err)
	}
	source := f.note.Metadata.Sources[0]
	f.change = memory.ApplicabilityRecord{Version: 1, ID: fmt.Sprintf("%x", sha256.Sum256([]byte("family"))),
		RequestID: "decision", Action: "declare", Basis: "owner_declaration", Scope: "user",
		Workspace: workspace, SessionID: "session", Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("preview"))),
		RequestDigest: fmt.Sprintf("%x", sha256.Sum256([]byte("request"))),
		Evidence: []memory.ApplicabilityBasis{{Key: f.note.Key, UID: f.note.Metadata.UID,
			Project: f.note.Metadata.Project, NoteRevision: f.note.Revision,
			Sources: []memory.ApplicabilitySource{{Workspace: source.Workspace, RunID: source.RunID,
				Sequence: source.Sequence, SHA256: source.SHA256, Start: source.Start, End: source.End,
				Speaker: source.Speaker, QuoteSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source.Quote)))}}}}}
	return f
}

func TestApplicabilityReceiptSurvivesWithdrawalAndRestart(t *testing.T) {
	memory.WithSQLLog(t, checkApplicabilityReceiptSurvivesWithdrawalAndRestart)
}

func checkApplicabilityReceiptSurvivesWithdrawalAndRestart(t *testing.T, backend *memory.TestLog) {
	f := newApplicabilityLedger(t, backend)
	first, err := f.store.ApplyApplicability(t.Context(), f.change)
	if err != nil || first.Revision != 2 || first.Applicability.State() != "active" {
		t.Fatalf("decision did not use the note ledger sequence: %+v %v", first, err)
	}
	withdraw := f.change
	withdraw.Action, withdraw.RequestID, withdraw.ExpectedRevision = "withdraw", "withdraw", first.Revision
	withdraw.RequestDigest = fmt.Sprintf("%x", sha256.Sum256([]byte("withdraw")))
	last, err := f.store.ApplyApplicability(t.Context(), withdraw)
	if err != nil || last.Revision != 3 || last.Applicability.State() != "withdrawn" {
		t.Fatalf("withdrawal did not append one decision: %+v %v", last, err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.store, err = backend.Open(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.store.ApplyApplicability(t.Context(), f.change)
	if err != nil || !reflect.DeepEqual(replay.Applicability, first.Applicability) ||
		replay.Revision != first.Revision || !replay.Time.Equal(first.Time) {
		t.Fatalf("old receipt was changed or treated as new: %+v %v", replay, err)
	}
	state, err := f.store.ApplicabilitySnapshot()
	if err != nil || state.Revision != 3 || len(state.Decisions) != 1 ||
		state.Decisions[0].Applicability.Action != "withdraw" {
		t.Fatalf("replay reactivated the decision: %+v %v", state, err)
	}
	changed := f.change
	changed.RequestDigest = fmt.Sprintf("%x", sha256.Sum256([]byte("different request")))
	if _, err := f.store.ApplyApplicability(t.Context(), changed); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("reused request ID accepted changed input: %v", err)
	}
}

func TestApplicabilityCASAdmitsOnlyOneConcurrentDecision(t *testing.T) {
	memory.WithSQLLog(t, checkApplicabilityCASAdmitsOnlyOneConcurrentDecision)
}

func checkApplicabilityCASAdmitsOnlyOneConcurrentDecision(t *testing.T, backend *memory.TestLog) {
	f := newApplicabilityLedger(t, backend)
	start, results := make(chan struct{}), make(chan error, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"first", "second"} {
		go func() {
			<-start
			change := f.change
			change.RequestID = id
			change.RequestDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
			_, err := f.store.ApplyApplicability(ctx, change)
			results <- err
		}()
	}
	close(start)
	success, conflict := 0, 0
	for range 2 {
		select {
		case err := <-results:
			switch {
			case err == nil:
				success++
			case errors.Is(err, memory.ErrConflict):
				conflict++
			default:
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("concurrent decisions did not return")
		}
	}
	state, err := f.store.ApplicabilitySnapshot()
	if err != nil || success != 1 || conflict != 1 || state.Revision != 2 || len(state.Decisions) != 1 {
		t.Fatalf("decision CAS was not atomic: success=%d conflict=%d %+v %v", success, conflict, state, err)
	}
}

func TestApplicabilityDoesNotBecomeANoteOrAliasItsSnapshots(t *testing.T) {
	memory.WithSQLLog(t, checkApplicabilityDoesNotBecomeANoteOrAliasItsSnapshots)
}

func checkApplicabilityDoesNotBecomeANoteOrAliasItsSnapshots(t *testing.T, backend *memory.TestLog) {
	f := newApplicabilityLedger(t, backend)
	expires := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	f.change.ExpiresAt = &expires
	first, err := f.store.ApplyApplicability(t.Context(), f.change)
	if err != nil {
		t.Fatal(err)
	}
	f.change.Evidence[0].Sources[0].RunID = "mutated-input"
	*f.change.ExpiresAt = expires.Add(time.Hour)
	first.Applicability.Evidence[0].Sources[0].RunID = "mutated-result"
	snapshot, err := f.store.ApplicabilitySnapshot()
	if err != nil || len(snapshot.Entries) != 1 || snapshot.Entries[0].Key != f.note.Key {
		t.Fatalf("applicability leaked into the note snapshot: %+v %v", snapshot.Entries, err)
	}
	snapshot.Decisions[0].Applicability.Evidence[0].UID = "mutated-snapshot"
	snapshot.Entries[0].Metadata.Sources[0].Quote = "mutated-note"
	records, err := f.store.Records()
	if err != nil {
		t.Fatal(err)
	}
	records[1].Applicability.Evidence[0].Sources[0].RunID = "mutated-history"
	receipt, found, err := f.store.ApplicabilityReceipt("decision")
	if err != nil || !found || receipt.Applicability.Evidence[0].Sources[0].RunID != "R1" ||
		receipt.Applicability.Evidence[0].UID != f.note.Metadata.UID ||
		!receipt.Applicability.ExpiresAt.Equal(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("mutable snapshots changed durable consent: %+v %v", receipt, err)
	}
	for _, scope := range []string{"user", "all"} {
		query := memory.Query{Scope: scope, IncludeInactive: true, IncludeRetracted: true}
		want := 0
		if scope == "all" {
			query.Workspace, want = f.note.Workspace, 1
		}
		got, err := f.store.Search(query)
		if err != nil || len(got.Entries) != want || len(got.Excluded) != 0 {
			t.Fatalf("applicability leaked into ordinary search: %+v %v", got, err)
		}
	}
	if _, err := f.store.Get(memory.Key{Scope: "user", ID: f.change.ID}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("an applicability family became a note: %v", err)
	}
	note := memory.Change{Key: memory.Key{Scope: "user", ID: "separate"}, RequestID: "decision", Content: "Separate note."}
	if _, err := f.store.Apply(t.Context(), note, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatalf("applicability collided with the existing receipt namespace: %v", err)
	}
}

func TestApplicabilityErasureRetainsOnlyHashedEvidenceAndReceipts(t *testing.T) {
	memory.WithSQLLog(t, checkApplicabilityErasureRetainsOnlyHashedEvidenceAndReceipts)
}

func checkApplicabilityErasureRetainsOnlyHashedEvidenceAndReceipts(t *testing.T, backend *memory.TestLog) {
	f := newApplicabilityLedger(t, backend)
	first, err := f.store.ApplyApplicability(t.Context(), f.change)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Erase(t.Context(), memory.EraseRequest{Keys: []memory.Key{f.note.Key},
		RequestID: "erase", Origin: memory.Origin{Kind: "owner"}}); err != nil {
		t.Fatal(err)
	}
	liveReceipt, liveFound, err := f.store.ApplicabilityReceipt(f.change.RequestID)
	if err != nil || !liveFound || !reflect.DeepEqual(liveReceipt.Applicability, first.Applicability) {
		t.Fatalf("erasure lost the live receipt index: %+v %v", liveReceipt, err)
	}
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.store, err = backend.Open(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	receipt, found, err := f.store.ApplicabilityReceipt(f.change.RequestID)
	if err != nil || !found || !reflect.DeepEqual(receipt.Applicability, first.Applicability) {
		t.Fatalf("erasure/restart lost the original receipt: %+v %v", receipt, err)
	}
	note, err := f.store.Get(f.note.Key)
	if err != nil || !note.Erased || note.Content != "" {
		t.Fatalf("a receipt restored erased text: %+v %v", note, err)
	}
	raw, err := backend.Read(t, f.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{f.note.Content, f.note.Metadata.Sources[0].Quote} {
		if bytes.Contains(raw, []byte(text)) {
			t.Fatalf("erased text remained in the ledger: %q", text)
		}
	}
	state, err := f.store.ApplicabilitySnapshot()
	if err != nil || len(state.Decisions) != 1 || state.Decisions[0].Revision != first.Revision {
		t.Fatalf("erasure did not replace the latest decision index: %+v %v", state, err)
	}
}

func TestApplicabilityKeepsHistoricalExclusionsWithoutChangingLatestRecall(t *testing.T) {
	memory.WithSQLLog(t, checkApplicabilityKeepsHistoricalExclusionsWithoutChangingLatestRecall)
}

func checkApplicabilityKeepsHistoricalExclusionsWithoutChangingLatestRecall(t *testing.T, backend *memory.TestLog) {
	for _, kind := range []string{"presumed", "self", "explicit", "merge", "forgotten"} {
		t.Run(kind, func(t *testing.T) {
			f := newApplicabilityLedger(t, backend)
			entry := f.note
			apply := func(id string, content string, meta *memory.Metadata, retract bool) memory.Entry {
				t.Helper()
				next, err := f.store.Apply(t.Context(), memory.Change{Key: entry.Key, RequestID: id, ExpectedRevision: entry.Revision, Content: content, Metadata: meta, Retract: retract}, memory.Origin{Kind: "memory_policy", RunID: id})
				if err != nil {
					t.Fatal(err)
				}
				entry = next
				return next
			}
			meta := entry.Metadata.Clone()
			if kind != "explicit" && kind != "forgotten" {
				meta.Kind = "inferred"
				meta.Presumption = &memory.Presumption{Sessions: []string{"one", "two"}, ConfirmedIn: "two"}
			}
			if kind == "self" {
				meta.Type, meta.Subject, meta.Side, meta.Kind, meta.Presumption = "lesson", "self", "improve", "observed", nil
				meta.Self = &memory.Self{Units: []string{"one", "two"}, ConfirmedIn: "two"}
				meta.Sources[0].Evidence = "owner"
				newEntry, err := f.store.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: entry.Workspace, ID: "lesson-self"}, RequestID: "self", Content: entry.Content, Metadata: meta}, memory.Origin{Kind: "memory_policy", RunID: "self"})
				if err != nil {
					t.Fatal(err)
				}
				entry = newEntry
			} else {
				apply("prepare", entry.Content, meta, false)
			}
			if kind == "explicit" {
				older := meta.Clone()
				older.Kind = "inferred"
				older.Presumption = &memory.Presumption{Sessions: []string{"one", "two"}, ConfirmedIn: "two"}
				apply("older-inference", entry.Content, older, false)
				apply("explicit-nearest", entry.Content, meta.Clone(), false)
			}
			original := entry
			retraction := meta.Clone()
			if kind != "merge" {
				other := retraction.Sources[0]
				other.RunID = "new-contradiction"
				other.SHA256 = strings.Repeat("c", 64)
				if kind == "self" {
					other.Speaker, other.Evidence = "tool", "receipt"
				}
				retraction.Sources = []memory.Source{other}
			}
			if kind == "forgotten" {
				retraction.Forgotten = true
			}
			apply("retract", "", retraction, true)
			before, err := f.store.Contradicted()
			if err != nil {
				t.Fatal(err)
			}
			want := kind == "presumed" || kind == "self"
			if (len(before) > 0) != want {
				t.Fatalf("existing contradiction predicate changed for %s: %+v", kind, before)
			}
			apply("restore", original.Content, original.Metadata.Clone(), false)
			latest, err := f.store.Contradicted()
			if err != nil || len(latest) != 0 {
				t.Fatalf("ordinary latest recall changed: %+v %v", latest, err)
			}
			fixed, err := f.store.ApplicabilityInvalidated()
			if err != nil {
				t.Fatal(err)
			}
			want = want || kind == "forgotten"
			if slices.Contains(fixed, original.Metadata.Sources[0]) != want {
				t.Fatalf("historical exclusion lost or falsely added for %s: %+v", kind, fixed)
			}
		})
	}
}
