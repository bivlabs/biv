package memory

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type TestLog struct{ dbs map[string]*sqlite.DB }

func WithSQLLog(t *testing.T, check func(*testing.T, *TestLog)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { check(t, &TestLog{dbs: map[string]*sqlite.DB{}}) })
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func testDB(t *testing.T) *sqlite.DB { t.Helper(); return storagecheck.ProfileDB(t, t.TempDir()) }

func (b *TestLog) Open(t *testing.T, path string) (*Store, error) {
	t.Helper()
	if b.dbs == nil {
		b.dbs = map[string]*sqlite.DB{}
	}
	ctx := testContext(t)
	if db := b.dbs[path]; db != nil {
		return OpenSQL(ctx, db)
	}
	db := testDB(t)
	legacy, _, err := ReadLegacy(path)
	if err != nil {
		return nil, err
	}
	if err = ImportLegacy(ctx, db, legacy); err != nil {
		return nil, err
	}
	s, err := OpenSQL(ctx, db)
	if err != nil {
		return nil, err
	}
	b.dbs[path] = db
	return s, nil
}

func (b *TestLog) Read(t *testing.T, path string) ([]byte, error) {
	t.Helper()
	db := b.dbs[path]
	if db == nil {
		return os.ReadFile(path)
	}
	ctx := testContext(t)
	var buf bytes.Buffer
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT raw FROM memory_event ORDER BY rev")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			buf.Write(raw)
			buf.WriteByte('\n')
		}
		return rows.Err()
	})
	return buf.Bytes(), err
}

func (b *TestLog) Corrupt(t *testing.T, path string, raw []byte) error {
	t.Helper()
	db := b.dbs[path]
	ctx := testContext(t)
	return db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO memory_event SELECT max(rev)+1,'applicability',0,'','','','','','','','','','',0,? FROM memory_event`, raw)
		return err
	})
}
