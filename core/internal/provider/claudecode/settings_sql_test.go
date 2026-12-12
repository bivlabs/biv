package claudecode

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func settingsDB(t *testing.T, path string) (*sqlite.DB, *SQLStore) {
	t.Helper()
	db := storagecheck.Database(t, path)
	s, err := OpenSQL(t.Context(), db)
	storagecheck.OK(t, err)
	return db, s
}

func sqlFixture(t *testing.T) settingsFixture {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, s := settingsDB(t, path)
	return settingsFixture{
		install: func(name string) {
			storagecheck.Install(t, name, filepath.Join(dir, settingsFile))
			legacy, _, err := ReadLegacy(filepath.Join(dir, settingsFile))
			if err == nil {
				storagecheck.OK(t, ImportLegacy(ctx, db, legacy))
			} else {
				if !errors.Is(err, errUnreadableSetting) {
					t.Fatal(err)
				}
				storagecheck.OK(t, s.save(ctx, Settings{}, false))
			}
			storagecheck.OK(t, db.Close())
			db, s = settingsDB(t, path)
		},
		read: func() (Settings, error) { return s.Read(ctx) },
		open: func() (*Route, error) { return OpenRouteWithStore(ctx, dir, nil, s) },
	}
}

func TestSQLRouteRejectsMissingExecutableAndKeepsSettingOnAbort(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, s := settingsDB(t, filepath.Join(dir, "state.sqlite"))
	storagecheck.OK(t, s.Write(ctx, Settings{Enabled: true}))
	if route, err := OpenRouteWithStore(ctx, dir, nil, s); err == nil || route != nil {
		t.Fatalf("started with missing executable: %v, %v", route, err)
	}
	want := Settings{Executable: "/retained/while/disabled"}
	storagecheck.OK(t, s.Write(ctx, want))
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER abort_setting AFTER INSERT ON claudecode_setting
			BEGIN SELECT RAISE(ABORT, 'reject replacement'); END`)
		return err
	}))
	if err := s.Write(ctx, Settings{Enabled: true, Executable: "/other"}); err == nil {
		t.Fatal("rejected setting was written")
	}
	got, err := s.Read(ctx)
	storagecheck.OK(t, err)
	if got != want {
		t.Fatalf("setting after abort = %+v, want %+v", got, want)
	}
}
