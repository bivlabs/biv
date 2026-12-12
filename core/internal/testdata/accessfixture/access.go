package accessfixture

import (
	"context"
	"database/sql"
	"errors"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func Open(t *testing.T, ctx context.Context, c access.Config) (*access.Manager, error) {
	t.Helper()
	path := filepath.Join(filepath.Dir(c.Directory), "state.sqlite")
	return OpenDB(t, ctx, storagecheck.Database(t, path), c)
}
func OpenDB(t *testing.T, ctx context.Context, db *sqlite.DB, c access.Config) (*access.Manager, error) {
	t.Helper()
	var initialized bool
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='access_state')`).Scan(&initialized)
	})
	if err != nil {
		return nil, err
	}
	if !initialized {
		if err := access.CreateEnvelope(ctx, c); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		l, _, err := access.ReadLegacy(filepath.Join(c.Directory, "auth-state.json"))
		if err != nil {
			return nil, err
		}
		if err := access.ImportLegacy(ctx, db, l); err != nil {
			return nil, err
		}
	}
	return access.OpenSQL(ctx, db, c)
}
