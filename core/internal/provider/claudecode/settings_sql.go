package claudecode

import (
	"context"
	"database/sql"
	"embed"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed [0-9]*.sql
var migrations embed.FS

type SQLStore struct{ db *sqlite.DB }

var _ SettingsStore = (*SQLStore)(nil)

func OpenSQL(ctx context.Context, db *sqlite.DB) (*SQLStore, error) {
	if err := sqlite.MigrateSet(ctx, db, "claudecode", migrations); err != nil {
		return nil, err
	}
	return &SQLStore{db}, nil
}

func (s *SQLStore) Read(ctx context.Context) (Settings, error) {
	var value Settings
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		v, _, err := legacySQL(ctx, tx)
		if v != nil {
			value = *v
		}
		return err
	})
	if err != nil {
		return Settings{}, err
	}
	return value, nil
}

func (s *SQLStore) Write(ctx context.Context, settings Settings) error {
	return s.save(ctx, settings, true)
}

func (s *SQLStore) save(ctx context.Context, value Settings, readable bool) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO claudecode_setting(id,readable,enabled,executable)
			VALUES (1,?,?,?)`, readable, value.Enabled, value.Executable)
		return err
	})
}
