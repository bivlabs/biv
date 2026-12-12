package legacyio

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type Difference struct{ Path, Detail string }

func Differences(want, got any) ([]Difference, error) {
	decode := func(v any) (any, error) {
		b, e := json.Marshal(v)
		if e != nil {
			return nil, e
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var out any
		e = d.Decode(&out)
		return out, e
	}
	a, e := decode(want)
	if e != nil {
		return nil, e
	}
	b, e := decode(got)
	if e != nil {
		return nil, e
	}
	var diff []Difference
	var visit func(string, any, any)
	visit = func(p string, a, b any) {
		if reflect.DeepEqual(a, b) {
			return
		}
		switch x := a.(type) {
		case map[string]any:
			if y, ok := b.(map[string]any); ok {
				var keys []string
				for k := range x {
					keys = append(keys, k)
				}
				for k := range y {
					if _, ok := x[k]; !ok {
						keys = append(keys, k)
					}
				}
				sort.Strings(keys)
				for _, k := range keys {
					v, has := x[k]
					w, exists := y[k]
					path := fmt.Sprintf("%s[%q]", p, k)
					switch {
					case !has:
						diff = append(diff, Difference{path, "unexpected"})
					case !exists:
						diff = append(diff, Difference{path, "missing"})
					default:
						visit(path, v, w)
					}
				}
				return
			}
		case []any:
			if y, ok := b.([]any); ok {
				if len(x) != len(y) {
					diff = append(diff, Difference{p, fmt.Sprintf("count: want %d, got %d", len(x), len(y))})
				}
				for i := 0; i < min(len(x), len(y)); i++ {
					visit(fmt.Sprintf("%s[%d]", p, i), x[i], y[i])
				}
				return
			}
		}
		diff = append(diff, Difference{p, "changed"})
	}
	visit("$", a, b)
	return diff, nil
}

func Import(ctx context.Context, db *sqlite.DB, owner string, conflict error, inspect func(*sql.Tx) (empty, equal bool, err error), insert func(*sql.Tx) error) error {
	return db.Write(ctx, func(tx *sql.Tx) error {
		prior, err := Imported(ctx, tx, owner)
		if err != nil {
			return err
		}
		empty, equal, err := inspect(tx)
		if err != nil {
			return errors.Join(conflict, err)
		}
		if equal && (prior || !empty) {
			return nil
		}
		if !equal {
			if prior || !empty {
				return fmt.Errorf("%w: %s contains different data", conflict, owner)
			}
			if err := insert(tx); err != nil {
				return err
			}
			_, same, err := inspect(tx)
			if err != nil {
				return err
			}
			if !same {
				return fmt.Errorf("%s: SQL representation differs after import", owner)
			}
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS legacy_imported(owner TEXT PRIMARY KEY) STRICT`); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO legacy_imported(owner) VALUES (?)`, owner)
		return err
	})
}

func HasSchema(ctx context.Context, tx *sql.Tx, owner string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)`, "schema_migrations_"+owner).Scan(&exists)
	return exists, err
}

func ImportSnapshot[T, U any](ctx context.Context, db *sqlite.DB, name string, want *T, conflict error, load func(context.Context, *sql.Tx) (U, bool, error), put func(context.Context, *sql.Tx, T) error) error {
	return Import(ctx, db, name, conflict, func(tx *sql.Tx) (bool, bool, error) {
		got, empty, err := load(ctx, tx)
		if err != nil {
			return false, false, err
		}
		diff, err := Differences(want, got)
		return empty, len(diff) == 0, err
	}, func(tx *sql.Tx) error { return put(ctx, tx, *want) })
}
func CompareSnapshot[T, U any](ctx context.Context, db *sqlite.DB, name string, want *T, load func(context.Context, *sql.Tx) (U, bool, error)) ([]Difference, error) {
	var diff []Difference
	err := db.Read(ctx, func(tx *sql.Tx) error {
		exists, err := HasSchema(ctx, tx, name)
		if err != nil {
			return err
		}
		if !exists {
			if want != nil {
				diff = []Difference{{"$", "SQL store missing"}}
			}
			return nil
		}
		got, empty, err := load(ctx, tx)
		if err != nil {
			return err
		}
		if want == nil && empty {
			prior, err := Imported(ctx, tx, name)
			if err == nil && prior {
				diff = []Difference{{"$", "unexpected imported store"}}
			}
			return err
		}
		diff, err = Differences(want, got)
		return err
	})
	return diff, err
}
func Imported(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='legacy_imported')`).Scan(&exists)
	if err != nil || !exists {
		return false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM legacy_imported WHERE owner=?)`, name).Scan(&exists)
	return exists, err
}
