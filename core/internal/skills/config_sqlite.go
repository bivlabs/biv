package skills

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed migrations/*.sql
var catalogMigrations embed.FS

type sqlConfig struct{ db *sqlite.DB }

var _ configStore = sqlConfig{}

func OpenSQL(ctx context.Context, db *sqlite.DB, userRoot string) (Catalog, error) {
	store, err := openSQLConfig(ctx, db)
	if err != nil {
		return Catalog{}, err
	}
	return Catalog{UserRoot: userRoot, store: store}, nil
}

func openSQLConfig(ctx context.Context, db *sqlite.DB) (sqlConfig, error) {
	scripts, err := fs.Sub(catalogMigrations, "migrations")
	if err != nil {
		return sqlConfig{}, err
	}
	if err := sqlite.MigrateSet(ctx, db, "skills", scripts); err != nil {
		return sqlConfig{}, errors.Join(ErrConfiguration, err)
	}
	if _, err := readConfigSnapshot(ctx, db, loadConfiguration); err != nil {
		return sqlConfig{}, err
	}
	return sqlConfig{db}, nil
}

func loadDocument(ctx context.Context, tx *sql.Tx, name string) (sql.NullString, error) {
	var body sql.NullString
	var intact bool
	err := tx.QueryRowContext(ctx, `
		SELECT body = ?, (SELECT CASE WHEN length(CAST(body AS BLOB)) <= ? THEN body ELSE '' END
		        FROM skills_catalog WHERE name = ?)
		FROM skills_catalog WHERE name = 'marker'`,
		initializedContent, maxConfigurationBytes, name).Scan(&intact, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return sql.NullString{}, errors.Join(ErrConfiguration, fs.ErrNotExist)
	}
	if err != nil || !intact {
		return sql.NullString{}, errors.Join(ErrConfiguration, err)
	}
	return body, nil
}

func loadConfiguration(ctx context.Context, tx *sql.Tx) (configuration, error) {
	body, err := loadDocument(ctx, tx, "state")
	if err != nil {
		return configuration{}, err
	}
	if !body.Valid {
		return configuration{}, errors.Join(ErrConfiguration, fs.ErrNotExist)
	}
	return decodeConfiguration([]byte(body.String))
}

func loadFolders(ctx context.Context, tx *sql.Tx) (folderDecisions, error) {
	body, err := loadDocument(ctx, tx, "folders")
	if err != nil {
		return folderDecisions{}, err
	}
	if !body.Valid {
		return folderDecisions{Version: 1, Folders: map[string]string{}}, nil
	}
	return decodeFolderDecisions([]byte(body.String))
}

func readConfigSnapshot[T any](ctx context.Context, db *sqlite.DB, load func(context.Context, *sql.Tx) (T, error)) (T, error) {
	var state T
	err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		state, err = load(ctx, tx)
		return err
	})
	if err != nil && !errors.Is(err, ErrConfiguration) {
		err = errors.Join(ErrConfiguration, err)
	}
	return state, err
}

func (c sqlConfig) configuration() (configuration, error) {
	return readConfigSnapshot(context.Background(), c.db, loadConfiguration)
}

func (c sqlConfig) folderDecisions() (folderDecisions, error) {
	return readConfigSnapshot(context.Background(), c.db, loadFolders)
}

func (c sqlConfig) update(ctx context.Context, change func(*configuration) (bool, error)) error {
	return updateDocument(ctx, c.db, "state", loadConfiguration, change, encodeConfiguration)
}

func (c sqlConfig) updateFolders(ctx context.Context, change func(*folderDecisions) (bool, error)) error {
	return updateDocument(ctx, c.db, "folders", loadFolders, change, func(state folderDecisions) ([]byte, error) {
		return json.Marshal(state)
	})
}

func updateDocument[T any](ctx context.Context, db *sqlite.DB, name string, load func(context.Context, *sql.Tx) (T, error),
	change func(*T) (bool, error), encode func(T) ([]byte, error)) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		state, err := load(ctx, tx)
		if err != nil {
			return err
		}
		if changed, err := change(&state); err != nil || !changed {
			return err
		}
		data, err := encode(state)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO skills_catalog (name, body) VALUES (?, ?)
			ON CONFLICT(name) DO UPDATE SET body = excluded.body`, name, string(data))
		return err
	})
}
