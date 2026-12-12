package modelroster

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed [0-9]*.sql
var migrations embed.FS

type SQLStore struct{ db *sqlite.DB }

var _ State = (*SQLStore)(nil)

func OpenSQL(ctx context.Context, db *sqlite.DB) (*SQLStore, error) {
	if err := sqlite.MigrateSet(ctx, db, "modelroster", migrations); err != nil {
		return nil, err
	}
	if _, err := readState(ctx, db, loadRoster); err != nil {
		return nil, err
	}
	return &SQLStore{db}, nil
}

func readState[T any](ctx context.Context, db *sqlite.DB, load func(context.Context, *sql.Tx) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var value T
	err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		value, err = load(ctx, tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, errors.Join(ErrConfiguration, err)
	}
	return value, nil
}

func loadRoster(ctx context.Context, tx *sql.Tx) (Document, error) {
	var version int
	if err := tx.QueryRowContext(ctx, `SELECT version FROM roster_initialized WHERE version=1`).Scan(&version); err != nil {
		return Document{}, err
	}
	doc := Empty()
	counts := make(map[string]int)
	rows, err := tx.QueryContext(ctx, `SELECT provider, model_count FROM roster_provider`)
	if err != nil {
		return Document{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return Document{}, err
		}
		if !slices.Contains(Providers, name) {
			return Document{}, ErrConfiguration
		}
		counts[name] = n
	}
	if err := rows.Err(); err != nil || len(counts) != len(Providers) {
		return Document{}, errors.Join(ErrConfiguration, err)
	}
	models, err := tx.QueryContext(ctx, `SELECT provider, position, model FROM roster_model ORDER BY provider, position`)
	if err != nil {
		return Document{}, err
	}
	defer models.Close()
	for models.Next() {
		var name, model string
		var pos int
		if err := models.Scan(&name, &pos, &model); err != nil {
			return Document{}, err
		}
		if pos != len(doc.Providers[name]) {
			return Document{}, ErrConfiguration
		}
		doc.Providers[name] = append(doc.Providers[name], model)
	}
	if err := models.Err(); err != nil {
		return Document{}, err
	}
	for name, n := range counts {
		if len(doc.Providers[name]) != n {
			return Document{}, ErrConfiguration
		}
	}
	return Normalize(doc)
}

func (s *SQLStore) Get() (Document, error) {
	return readState(context.Background(), s.db, loadRoster)
}

func (s *SQLStore) Models(name string) ([]string, error) {
	doc, err := s.Get()
	if err != nil {
		return nil, err
	}
	if models, ok := doc.Providers[name]; ok {
		return models, nil
	}
	return []string{}, nil
}

func (s *SQLStore) Put(ctx context.Context, input Document) (Document, error) {
	doc, err := Normalize(input)
	if err != nil {
		return Document{}, err
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := loadRoster(ctx, tx)
		if err != nil {
			return errors.Join(ErrConfiguration, err)
		}
		if equal(current, doc) {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM roster_model`); err != nil {
			return err
		}
		return insertModels(ctx, tx, doc)
	})
	if err != nil {
		return Document{}, err
	}
	return doc, nil
}

func insertModels(ctx context.Context, tx *sql.Tx, doc Document) error {
	for _, name := range Providers {
		models := doc.Providers[name]
		if _, err := tx.ExecContext(ctx, `UPDATE roster_provider SET model_count=? WHERE provider=?`, len(models), name); err != nil {
			return err
		}
		for pos, model := range models {
			if _, err := tx.ExecContext(ctx, `INSERT INTO roster_model(provider, position, model) VALUES (?,?,?)`, name, pos, model); err != nil {
				return err
			}
		}
	}
	return nil
}
