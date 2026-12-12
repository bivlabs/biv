package modelroster

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func rosterDB(t *testing.T, path string) *sqlite.DB {
	t.Helper()
	db := storagecheck.Database(t, path)
	return db
}

func sqlFixture(t *testing.T, fixture string) (State, error) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db := rosterDB(t, path)
	s, err := OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	if fixture == "fresh" {
		return s, nil
	}
	legacy, _, err := legacyFixture(t, fixture)
	if fixture == "marker-only" {
		if !errors.Is(err, ErrConfiguration) {
			t.Fatalf("unexpected marker-only file state: %v", err)
		}
		storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM roster_provider`)
			return err
		}))
	} else {
		storagecheck.OK(t, err)
		storagecheck.OK(t, ImportLegacy(ctx, db, legacy))
	}
	storagecheck.OK(t, db.Close())
	reopened, err := OpenSQL(ctx, rosterDB(t, path))
	if err != nil {
		return nil, err
	}
	return reopened, nil
}

func TestAbortedRosterReplacementKeepsPreviousModels(t *testing.T) {
	ctx := t.Context()
	db := rosterDB(t, filepath.Join(t.TempDir(), "state.sqlite"))
	s, err := OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	old := Empty()
	old.Providers["openai"] = []string{"kept"}
	_, err = s.Put(ctx, old)
	storagecheck.OK(t, err)
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER abort_roster BEFORE INSERT ON roster_model
			WHEN NEW.position=1 BEGIN SELECT RAISE(ABORT, 'stop replacement'); END`)
		return err
	}))
	next := Empty()
	next.Providers["openai"] = []string{"first", "second"}
	if _, err := s.Put(ctx, next); err == nil {
		t.Fatal("replacement succeeded")
	}
	got, err := s.Models("openai")
	storagecheck.OK(t, err)
	if !reflect.DeepEqual(got, old.Providers["openai"]) {
		t.Fatalf("saw partially replaced roster %q", got)
	}
}

func TestSQLDefaultCanBePinnedAndClearedAcrossReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db := rosterDB(t, path)
	s, err := OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	pin := Default{Provider: "openai", Auth: "oauth", Model: "outside-roster", Effort: "high"}
	_, err = s.SetDefault(ctx, &pin)
	storagecheck.OK(t, err)
	storagecheck.OK(t, db.Close())
	db = rosterDB(t, path)
	s, err = OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	got, err := s.Default()
	storagecheck.OK(t, err)
	if got == nil || *got != pin {
		t.Fatalf("reopened pin = %+v", got)
	}
	_, err = s.SetDefault(ctx, nil)
	storagecheck.OK(t, err)
	storagecheck.OK(t, db.Close())
	s, err = OpenSQL(ctx, rosterDB(t, path))
	storagecheck.OK(t, err)
	got, err = s.Default()
	storagecheck.OK(t, err)
	if got != nil {
		t.Fatalf("cleared pin reappeared: %+v", got)
	}
}
