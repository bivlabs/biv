package drafts

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func sqlTestPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	storagecheck.OK(t, os.Chmod(dir, 0700))
	return filepath.Join(dir, "profile.db")
}

func openTestSQLite(t *testing.T, path string) *SQLiteStore {
	t.Helper()
	db := storagecheck.Database(t, path)
	s, err := OpenSQLite(t.Context(), db)
	storagecheck.OK(t, err)
	return s
}

func withSQLite(t *testing.T, run func(*testing.T, func() Saver)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		path := sqlTestPath(t)
		var s *SQLiteStore
		run(t, func() Saver {
			if s != nil {
				storagecheck.OK(t, s.db.Close())
			}
			s = openTestSQLite(t, path)
			return s
		})
	})
}

func TestAbortedDraftEvictionPreservesCurrentAndReceipts(t *testing.T) {
	s := openTestSQLite(t, sqlTestPath(t))
	ctx := t.Context()
	key := Key{Workspace: "/work"}
	first := Change{Key: key, RequestID: "first", Text: "keep"}
	oldest, err := s.Put(ctx, first)
	storagecheck.OK(t, err)
	for rev := uint64(1); rev < 32; rev++ {
		_, err := s.Put(ctx, Change{Key: key, RequestID: fmt.Sprintf("edit-%d", rev), ExpectedRevision: rev, Text: "keep"})
		storagecheck.OK(t, err)
	}
	before, err := s.Get(ctx, key)
	storagecheck.OK(t, err)
	storagecheck.OK(t, s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER fail_eviction AFTER DELETE ON drafts_receipts
			BEGIN SELECT RAISE(ABORT, 'eviction aborted'); END`)
		return err
	}))
	clear := Change{Key: key, RequestID: "clear", ExpectedRevision: 32}
	if receipt, err := s.Put(ctx, clear); err == nil || receipt != (Receipt{}) {
		t.Fatalf("aborted clear returned %v, %v", receipt, err)
	}
	after, err := s.Get(ctx, key)
	storagecheck.OK(t, err)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("aborted clear changed draft: got %+v, want %+v", after, before)
	}
	retry, err := s.Put(ctx, first)
	storagecheck.OK(t, err)
	if retry != oldest {
		t.Fatalf("aborted clear replaced oldest receipt: got %+v, want %+v", retry, oldest)
	}
	storagecheck.OK(t, s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TRIGGER fail_eviction`)
		return err
	}))
	clear.Text = "replacement"
	saved, err := s.Put(ctx, clear)
	storagecheck.OK(t, err)
	if saved.Revision != before.Revision+1 {
		t.Fatalf("next save after abort: %+v", saved)
	}
}
