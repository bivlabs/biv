package cli

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func TestStorageActiveConsentVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	storageOK(t, os.Chmod(dir, 0700))
	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	storageOK(t, err)
	defer func() { storageOK(t, db.Close()) }()
	_, err = consent.OpenSQL(ctx, db)
	storageOK(t, err)
	storageOK(t, checkActiveVersions(ctx, db))
	storageOK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE schema_migrations_consent SET version=2`)
		return err
	}))
	if err := checkActiveVersions(ctx, db); err == nil || !strings.Contains(err.Error(), "newer schema in schema_migrations_consent") {
		t.Fatalf("unexpected future version result: %v", err)
	}
}
