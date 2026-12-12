package cli

import (
	"database/sql"
	"maps"
	"os"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/service"
)

func TestActiveSchemaVersionsAreEveryStoresNewestMigration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	storageOK(t, os.Chmod(dir, 0700))
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	defer func() { storageOK(t, release()) }()
	path, err := resolveRuntimeStorage(t.Context(), dir)
	storageOK(t, err)
	s, err := openRuntimeState(t.Context(), dir, path, backends(nil))
	storageOK(t, err)
	defer func() { storageOK(t, s.close()) }()
	_, err = service.NewUploads(t.Context(), nil, s.db)
	storageOK(t, err)
	applied := map[string]int{}
	storageOK(t, s.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT name FROM sqlite_schema WHERE name GLOB 'schema_migrations*'`)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			names = append(names, name)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, name := range names {
			var version int
			if err := tx.QueryRowContext(t.Context(), "SELECT max(version) FROM "+name).Scan(&version); err != nil {
				return err
			}
			applied[name] = version
		}
		return rows.Err()
	}))
	if !maps.Equal(applied, activeSchemaVersions) {
		t.Fatalf("a fresh profile applies %v; the storage verifier knows %v", applied, activeSchemaVersions)
	}
}
