package core

import (
	"context"
	"database/sql"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func newTestEngine(t *testing.T, ctx context.Context, cfg Config) (*Engine, error) {
	t.Helper()
	if cfg.State == nil {
		cfg.State = statefixture.Stores(t, cfg.Directory)
	}
	return New(ctx, cfg)
}

func TestStorageRequiresState(t *testing.T) {
	if _, err := New(t.Context(), Config{Directory: t.TempDir()}); err == nil {
		t.Fatal("accepted nil State")
	}
}

func testLedger(t *testing.T, dir string) (*memory.Store, error) {
	t.Helper()
	return memory.OpenSQL(t.Context(), storagecheck.ProfileDB(t, dir))
}

func ledgerBytes(t *testing.T, dir string) []byte {
	t.Helper()
	db := storagecheck.ProfileDB(t, dir)
	var raw []byte
	storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT raw FROM memory_event ORDER BY rev`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			raw = append(append(raw, b...), '\n')
		}
		return rows.Err()
	}))
	return raw
}
