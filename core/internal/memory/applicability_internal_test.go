package memory

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestApplicabilityFailedAppendDoesNotAdvanceEitherIndex(t *testing.T) {
	for _, failure := range []string{"write", "sync", "limit", "cancel"} {
		t.Run(failure, func(t *testing.T) {
			workspace := t.TempDir()
			db := testDB(t)
			store, err := OpenSQL(t.Context(), db)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					t.Error(err)
				}
			})
			note, err := store.Apply(t.Context(), Change{Key: Key{Scope: "workspace", Workspace: workspace, ID: "source"},
				RequestID: "source", Content: "A source record."}, Origin{Kind: "operator"})
			if err != nil {
				t.Fatal(err)
			}
			change := ApplicabilityRecord{Version: 1, ID: strings.Repeat("a", 64), RequestID: "apply",
				Action: "declare", Basis: "owner_declaration", Scope: "user", Workspace: workspace, SessionID: "session",
				Digest: strings.Repeat("b", 64), RequestDigest: strings.Repeat("c", 64),
				Evidence: []ApplicabilityBasis{{Key: note.Key, UID: "m-aaaaaaaaaaaaaaaaaaaa", Project: "p-aaaaaaaaaaaaaaaa",
					NoteRevision: note.Revision, Sources: []ApplicabilitySource{{Workspace: workspace, RunID: "run",
						Sequence: 1, SHA256: strings.Repeat("d", 64), QuoteSHA256: strings.Repeat("e", 64),
						Start: 0, End: 3, Speaker: "owner"}}}}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			expected := ErrUncertain

			switch failure {
			case "write", "sync":
				stmt := `CREATE TRIGGER refuse_event BEFORE INSERT ON memory_event BEGIN SELECT RAISE(ABORT,'write failed'); END`
				if failure == "sync" {
					stmt = `CREATE TABLE fault_parent(id INTEGER PRIMARY KEY);CREATE TABLE fault_child(id INTEGER REFERENCES fault_parent(id) DEFERRABLE INITIALLY DEFERRED);CREATE TRIGGER refuse_commit AFTER INSERT ON memory_event BEGIN INSERT INTO fault_child VALUES(1); END`
				}
				if err := db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(stmt); return err }); err != nil {
					t.Fatal(err)
				}
			case "limit":
				store.size = maxLedger
				expected = ErrConflict
			case "cancel":
				cancel()
				expected = context.Canceled
			}
			_, err = store.ApplyApplicability(ctx, change)
			if !errors.Is(err, expected) || len(store.records) != 1 ||
				len(store.applicability) != 0 || len(store.applicabilityReceipts) != 0 {
				t.Fatalf("failed append advanced a decision or receipt: records=%d decisions=%d receipts=%d error=%v",
					len(store.records), len(store.applicability), len(store.applicabilityReceipts), err)
			}
			if errors.Is(expected, ErrUncertain) && !errors.Is(store.available(), ErrClosed) {
				t.Fatal("an uncertain append left the store writable")
			}

		})
	}
}
