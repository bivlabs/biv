package memory

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

const ProfileFile = "memory.jsonl"

type LegacyReport = legacyio.Report
type Legacy struct {
	records []Record
	present bool
}

var ErrImportConflict = errors.New("memory import conflict")

func ReadLegacy(path string) (Legacy, LegacyReport, error) {
	return ReadLegacySource(legacyio.Named(path))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	raw, err := source.Read(&r, maxLedger, func(i os.FileInfo) error {
		if i.Mode().Perm()&0077 != 0 {
			return ErrInvalid
		}
		return nil
	}, nil)
	if errors.Is(err, os.ErrNotExist) {
		r.Missing = true
		return Legacy{}, r, nil
	}
	if err != nil {
		return Legacy{}, r, errors.Join(ErrInvalid, err)
	}
	s := newStore(nil)
	for len(raw) > 0 {
		line, next, found := bytes.Cut(raw, []byte{'\n'})
		if !found {
			off := s.size
			r.TornTail = &off
			break
		}
		if err := s.replayRecord(line, len(line)+1); err != nil {
			return Legacy{}, r, fmt.Errorf("memory byte %d: %w", s.size, err)
		}
		last := &s.records[len(s.records)-1]
		last.raw = line
		kind := "change"
		if last.Applicability != nil {
			kind = "applicability"
		} else if last.Control != nil {
			kind = "control"
		}
		r.Counts[kind]++
		raw = next
	}
	return Legacy{s.records, true}, r, nil
}

func insertLegacy(ctx context.Context, tx *sql.Tx, records []Record) error {
	store := newStore(nil)
	for _, source := range records {
		raw := source.raw
		if err := store.replayRecord(raw, len(raw)+1); err != nil {
			return err
		}
		r := store.records[len(store.records)-1]
		r.raw = raw
		if err := insertEvent(ctx, tx, r); err != nil {
			return err
		}
		if err := (projection{tx, "main."}).apply(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

func expectedLedger(ctx context.Context, l Legacy, fn func(*sql.Tx) error) error {
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	defer pool.Close()
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scripts, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return err
	}
	for _, name := range scripts {
		ddl, err := migrationFiles.ReadFile(name)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, string(ddl)); err != nil {
			return err
		}
	}
	if err = insertLegacy(ctx, tx, l.records); err != nil {
		return err
	}
	return fn(tx)
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if !l.present {
		return nil
	}
	scripts, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	if err = sqlite.MigrateSet(ctx, db, "memory", scripts); err != nil {
		return err
	}
	return expectedLedger(ctx, l, func(want *sql.Tx) error {
		return legacyio.Import(ctx, db, "memory", ErrImportConflict, func(tx *sql.Tx) (bool, bool, error) {
			diff, empty, err := compareLedger(ctx, want, tx)
			return empty, len(diff) == 0, err
		}, func(tx *sql.Tx) error { return insertLegacy(ctx, tx, l.records) })
	})
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) (diff []legacyio.Difference, err error) {
	err = db.Read(ctx, func(tx *sql.Tx) error {
		exists, err := legacyio.HasSchema(ctx, tx, "memory")
		if err != nil {
			return err
		}
		if !exists {
			if l.present {
				diff = []legacyio.Difference{{Path: "$", Detail: "SQL store missing"}}
			}
			return nil
		}
		return expectedLedger(ctx, l, func(want *sql.Tx) error {
			var empty bool
			diff, empty, err = compareLedger(ctx, want, tx)
			if err != nil || len(diff) != 0 {
				return err
			}
			if !l.present && empty {
				prior, err := legacyio.Imported(ctx, tx, "memory")
				if prior {
					diff = []legacyio.Difference{{Path: "$", Detail: "unexpected imported store"}}
				}
				return err
			}
			view := newStore(nil)
			if err := readEvents(ctx, tx, view); err != nil {
				return err
			}
			records, err := view.Records()
			if err != nil {
				return err
			}
			if len(records) != len(l.records) {
				return errors.New("memory record count changed during replay")
			}
			for i, r := range records {
				if d, err := legacyio.Differences(l.records[i], r); err != nil {
					return err
				} else {
					for _, v := range d {
						v.Path = fmt.Sprintf("revision[%d]%s", i+1, v.Path)
						diff = append(diff, v)
					}
				}
			}
			return nil
		})
	})
	return
}

func compareLedger(ctx context.Context, want, got *sql.Tx) (diff []legacyio.Difference, empty bool, err error) {
	empty = true
	tables := append([]struct{ name, keys string }{{"memory_event", "rev"}, {"memory_pending_purge", "id"}}, summaryTables[:]...)
	for _, t := range tables {
		query := "SELECT * FROM " + t.name + " ORDER BY " + t.keys
		expected, e := want.QueryContext(ctx, query)
		if e != nil {
			return nil, false, e
		}
		actual, e := got.QueryContext(ctx, query)
		if e != nil {
			expected.Close()
			return nil, false, e
		}
		d, none, e := compareRows(t.name, t.keys, expected, actual)
		e = errors.Join(e, expected.Close(), actual.Close())
		if e != nil {
			return nil, false, e
		}
		diff = append(diff, d...)
		empty = empty && none
	}
	return
}

func compareRows(table, keys string, a, b *sql.Rows) ([]legacyio.Difference, bool, error) {
	cols, err := a.Columns()
	if err != nil {
		return nil, false, err
	}
	var indexes []int
	for _, k := range strings.Split(keys, ",") {
		i := slices.Index(cols, k)
		if i < 0 {
			return nil, false, fmt.Errorf("%s: missing key column %s", table, k)
		}
		indexes = append(indexes, i)
	}
	next := func(rows *sql.Rows) ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		values := make([]any, len(cols))
		args := make([]any, len(cols))
		for i := range args {
			args[i] = &values[i]
		}
		return values, rows.Scan(args...)
	}
	path := func(values []any) string {
		var key []string
		for _, i := range indexes {
			key = append(key, fmt.Sprintf("%s=%v", cols[i], values[i]))
		}
		return table + "[" + strings.Join(key, ",") + "]"
	}
	order := func(x, y []any) int {
		if x == nil {
			return 1
		}
		if y == nil {
			return -1
		}
		for _, i := range indexes {
			var c int
			switch v := x[i].(type) {
			case int64:
				w, ok := y[i].(int64)
				if !ok {
					return -1
				}
				c = cmp.Compare(v, w)
			case string:
				w, ok := y[i].(string)
				if !ok {
					return -1
				}
				c = strings.Compare(v, w)
			}
			if c != 0 {
				return c
			}
		}
		return 0
	}
	x, err := next(a)
	if err != nil {
		return nil, false, err
	}
	y, err := next(b)
	if err != nil {
		return nil, false, err
	}
	empty := y == nil
	var diff []legacyio.Difference
	for x != nil || y != nil {
		c := order(x, y)
		switch {
		case c < 0:
			diff = append(diff, legacyio.Difference{Path: path(x), Detail: "missing"})
		case c > 0:
			diff = append(diff, legacyio.Difference{Path: path(y), Detail: "unexpected"})
		default:
			for i := range x {
				if !reflect.DeepEqual(x[i], y[i]) {
					diff = append(diff, legacyio.Difference{Path: path(x) + "." + cols[i], Detail: "changed"})
				}
			}
		}
		if c <= 0 {
			x, err = next(a)
			if err != nil {
				return nil, false, err
			}
		}
		if c >= 0 {
			y, err = next(b)
			if err != nil {
				return nil, false, err
			}
		}
	}
	return diff, empty, nil
}
