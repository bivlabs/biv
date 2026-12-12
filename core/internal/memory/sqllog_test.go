package memory

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func execTestSQL(t *testing.T, db *sqlite.DB, stmt string) {
	t.Helper()
	ctx := testContext(t)
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, stmt); return err }))
}

func TestSQLWriteFailureDoesNotPublish(t *testing.T) {
	for _, f := range []struct{ name, ddl, message string }{
		{"summary", `CREATE TRIGGER fail BEFORE UPDATE ON memory_current BEGIN SELECT RAISE(ABORT,'summary rejected'); END`, "summary rejected"},
		{"commit", `CREATE TABLE parent(id INTEGER PRIMARY KEY); CREATE TABLE child(id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED); CREATE TRIGGER fail AFTER UPDATE ON memory_current BEGIN INSERT INTO child VALUES(42); END`, "FOREIGN KEY constraint failed"},
	} {
		t.Run(f.name, func(t *testing.T) {
			ctx := testContext(t)
			db := testDB(t)
			s, err := OpenSQL(ctx, db)
			storagecheck.OK(t, err)
			c := Change{Key: Key{Scope: "user", ID: "note"}, Content: "first", RequestID: "first"}
			o := Origin{Kind: "operator"}
			first, err := s.Apply(ctx, c, o)
			storagecheck.OK(t, err)
			execTestSQL(t, db, f.ddl)
			c.Content, c.RequestID, c.ExpectedRevision = "second", "second", first.Revision
			_, err = s.Apply(ctx, c, o)
			if !errors.Is(err, ErrUncertain) || !strings.Contains(err.Error(), f.message) {
				t.Fatalf("failed write: %v", err)
			}
			if _, err := s.Get(c.Key); !errors.Is(err, ErrClosed) {
				t.Fatalf("store remained available: %v", err)
			}
			if len(s.records) != 1 {
				t.Fatal("published uncommitted revision")
			}
			storagecheck.OK(t, s.Close())
			reopened, err := OpenSQL(ctx, db)
			storagecheck.OK(t, err)
			defer reopened.Close()
			got, err := reopened.Get(c.Key)
			if err != nil || got != first {
				t.Fatalf("recovered %+v, want %+v: %v", got, first, err)
			}
			if _, found, err := reopened.Receipt(ctx, c, o); found || err != nil {
				t.Fatalf("uncommitted receipt: %v, %v", found, err)
			}
			execTestSQL(t, db, "DROP TRIGGER fail")
			retry, err := reopened.Apply(ctx, c, o)
			if err != nil || retry.Revision != 2 {
				t.Fatalf("retry: %+v %v", retry, err)
			}
		})
	}
}

func TestSQLRepairSummariesFromEvents(t *testing.T) {
	b := TestLog{dbs: map[string]*sqlite.DB{}}
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	original := storagecheck.Install(t, "memory.jsonl", path)
	s, err := b.Open(t, path)
	storagecheck.OK(t, err)
	storagecheck.OK(t, s.Close())
	db := b.dbs[path]
	execTestSQL(t, db, `UPDATE memory_current SET erased=0; DELETE FROM memory_receipt WHERE request_id='style'; UPDATE memory_control_receipt SET rev=1; DELETE FROM memory_applicability_receipt; INSERT INTO workspace_project VALUES ('/extra','fake'); UPDATE user_model_fact SET confidence_kind='fake'`)
	ctx := testContext(t)
	s, err = OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	defer s.Close()
	raw, err := b.Read(t, path)
	storagecheck.OK(t, err)
	if !slices.Equal(raw, original) {
		t.Fatal("repair changed authoritative events")
	}
	storagecheck.OK(t, db.Read(ctx, func(tx *sql.Tx) error {
		var ok bool
		err := tx.QueryRowContext(ctx, `SELECT
 (SELECT erased FROM memory_current WHERE id='old')=1 AND
 (SELECT rev FROM memory_receipt WHERE request_id='style')=2 AND
 (SELECT rev FROM memory_control_receipt)=3 AND (SELECT rev FROM memory_applicability_receipt)=4 AND
 (SELECT count(*) FROM workspace_project)=1 AND (SELECT confidence_kind FROM user_model_fact)='explicit'`).Scan(&ok)
		if err == nil && !ok {
			t.Fatal("summary repair missed a divergent table")
		}
		return err
	}))
}

func TestHistoricalUserModel(t *testing.T) {
	b := TestLog{dbs: map[string]*sqlite.DB{}}
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	storagecheck.Install(t, "memory.jsonl", path)
	s, err := b.Open(t, path)
	storagecheck.OK(t, err)
	defer s.Close()
	ctx := testContext(t)
	c := s.records[1].Change
	c.Metadata = c.Metadata.Clone()
	due := time.Date(2042, 2, 3, 4, 5, 6, 123456789, time.UTC)
	c.Metadata.ReviewDueAt = &due
	c.Metadata.Kind = "inferred"
	c.Metadata.Presumption = &Presumption{Sessions: []string{"one", "two"}, ConfirmedIn: "two"}
	c.ExpectedRevision, c.RequestID = 2, "update"
	_, err = s.Apply(ctx, c, Origin{Kind: "owner"})
	storagecheck.OK(t, err)
	_, err = s.Erase(ctx, EraseRequest{Keys: []Key{c.Key}, RequestID: "erase-style", Origin: Origin{Kind: "owner"}})
	storagecheck.OK(t, err)
	rs, err := s.Records()
	storagecheck.OK(t, err)
	for _, tc := range []struct {
		at, rev                 uint64
		state, confidence, date string
	}{{1, 0, "", "", ""}, {5, 2, "active", "explicit", ""}, {6, 6, "active", "presumed", due.Format(time.RFC3339Nano)}, {7, 7, "erased", "presumed", due.Format(time.RFC3339Nano)}} {
		facts := UserModelAt(rs, tc.at)
		if tc.rev == 0 && len(facts) == 0 {
			continue
		}
		if len(facts) != 1 || facts[0].SourceRevision != tc.rev || facts[0].State != tc.state || facts[0].ConfidenceKind != tc.confidence || facts[0].ReviewDue != tc.date {
			t.Fatalf("fold at %d: %+v", tc.at, facts)
		}
	}
}

func TestSQLEraseRollback(t *testing.T) {
	b := TestLog{dbs: map[string]*sqlite.DB{}}
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	original := storagecheck.Install(t, "memory.jsonl", path)
	s, err := b.Open(t, path)
	storagecheck.OK(t, err)
	defer s.Close()
	db := b.dbs[path]
	execTestSQL(t, db, `CREATE TRIGGER reject_tombstone BEFORE INSERT ON memory_event BEGIN SELECT RAISE(ABORT,'no tombstone'); END`)
	key := Key{Scope: "workspace", Workspace: "/work", ID: "preference-style"}
	_, err = s.Erase(testContext(t), EraseRequest{Keys: []Key{key}, RequestID: "forget", Origin: Origin{Kind: "owner"}})
	if err == nil || !strings.Contains(err.Error(), "no tombstone") || errors.Is(err, ErrUncertain) {
		t.Fatalf("rewrite: %v", err)
	}
	raw, err := b.Read(t, path)
	storagecheck.OK(t, err)
	entry, err := s.Get(key)
	if err != nil || entry.Erased || !slices.Equal(raw, original) {
		t.Fatalf("partial erase: %+v, %v", entry, err)
	}
}
