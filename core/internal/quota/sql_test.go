package quota

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func quotaDB(t *testing.T, path string) (*sqlite.DB, *SQLStore) {
	t.Helper()
	db := storagecheck.Database(t, path)
	s, err := OpenSQL(t.Context(), db)
	storagecheck.OK(t, err)
	return db, s
}

func sqlFixture(t *testing.T) Recorder {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), stateFile)
	storagecheck.Install(t, "state.json", file)
	legacy, _, err := ReadLegacy(file)
	storagecheck.OK(t, err)
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, _ := quotaDB(t, path)
	storagecheck.OK(t, ImportLegacy(ctx, db, legacy))
	storagecheck.OK(t, db.Close())
	_, reopened := quotaDB(t, path)
	return reopened
}

func TestRecordKeepsEarlierWindowsAndRollsBackARejectedWindow(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, s := quotaDB(t, path)
	zone := time.FixedZone("", -7*60*60)
	at := time.Date(1600, 5, 1, 2, 3, 4, 123456789, zone)
	reset := at.Add(time.Hour)
	first := Status{Provider: "route", Auth: "oauth", Source: "query", ObservedAt: at,
		Windows: []Window{{Name: "family", UsedPercent: 99.5, ResetAt: &reset}}}
	latest := Status{Provider: first.Provider, Auth: first.Auth, Source: "response", ObservedAt: at.Add(time.Nanosecond),
		Windows: []Window{{Name: "week", UsedPercent: 50}}}
	storagecheck.OK(t, s.Record(first))
	storagecheck.OK(t, s.Record(latest))
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER abort_window BEFORE INSERT ON quota_window
			WHEN NEW.name='abort' BEGIN SELECT RAISE(ABORT, 'reject window'); END`)
		return err
	}))
	bad := latest
	bad.Windows = []Window{{Name: "visible-if-not-atomic"}, {Name: "abort"}}
	if err := s.Record(bad); err == nil {
		t.Fatal("record with failing window succeeded")
	}
	storagecheck.OK(t, db.Close())
	_, s = quotaDB(t, path)
	got, err := s.List()
	storagecheck.OK(t, err)
	if !reflect.DeepEqual(got, []Status{latest}) {
		t.Fatalf("latest after reopen: %+v", got)
	}
	routes, err := s.Routing()
	storagecheck.OK(t, err)
	latest.Windows = append(latest.Windows, first.Windows...)
	if !reflect.DeepEqual(routes, []Status{latest}) {
		t.Fatalf("routing after reopen: %+v", routes)
	}
}
