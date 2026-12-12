package quota

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed [0-9]*.sql
var migrations embed.FS

type SQLStore struct {
	db      *sqlite.DB
	mu      sync.Mutex
	changed chan struct{}
}

func (s *SQLStore) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

var _ Recorder = (*SQLStore)(nil)

func OpenSQL(ctx context.Context, db *sqlite.DB) (*SQLStore, error) {
	if err := sqlite.MigrateSet(ctx, db, "quota", migrations); err != nil {
		return nil, err
	}
	return &SQLStore{db: db, changed: make(chan struct{})}, nil
}

const operationTimeout = 5 * time.Second

func (s *SQLStore) read() (document, error) {
	ctx, cancel := context.WithTimeout(context.Background(), operationTimeout)
	defer cancel()
	var doc document
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		doc, err = loadQuota(ctx, tx)
		return err
	})
	if err != nil {
		return document{}, err
	}
	return doc, nil
}

func (s *SQLStore) List() ([]Status, error) {
	doc, err := s.read()
	return doc.Statuses, err
}

func (s *SQLStore) Routing() ([]Status, error) {
	doc, err := s.read()
	return doc.routing(), err
}

func loadQuota(ctx context.Context, tx *sql.Tx) (document, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, carried, provider, auth, binding, observed_at, source
		FROM quota_status ORDER BY carried, position`)
	if err != nil {
		return document{}, err
	}
	defer rows.Close()
	var doc document
	for rows.Next() {
		var id int64
		var carried bool
		var stamp string
		var s Status
		if err := rows.Scan(&id, &carried, &s.Provider, &s.Auth, &s.BindingID, &stamp, &s.Source); err != nil {
			return document{}, err
		}
		if err := s.ObservedAt.UnmarshalText([]byte(stamp)); err != nil {
			return document{}, errors.Join(ErrUnreadable, err)
		}
		s.Windows, err = loadWindows(ctx, tx, id)
		if err != nil {
			return document{}, err
		}
		if carried {
			if err := check(s, "carried"); err != nil {
				return document{}, errors.Join(ErrUnreadable, err)
			}
			doc.Carried = append(doc.Carried, s)
		} else {
			if err := validate(s); err != nil {
				return document{}, errors.Join(ErrUnreadable, err)
			}
			doc.Statuses = append(doc.Statuses, s)
		}
	}
	if err := rows.Err(); err != nil {
		return document{}, err
	}
	return doc, nil
}

func loadWindows(ctx context.Context, tx *sql.Tx, id int64) ([]Window, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, used_percent, minutes, reset_at
		FROM quota_window WHERE status=? ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var windows []Window
	for rows.Next() {
		var w Window
		var stamp string
		if err := rows.Scan(&w.Name, &w.UsedPercent, &w.Minutes, &stamp); err != nil {
			return nil, err
		}
		if stamp != "" {
			w.ResetAt = new(time.Time)
			if err := w.ResetAt.UnmarshalText([]byte(stamp)); err != nil {
				return nil, errors.Join(ErrUnreadable, err)
			}
		}
		windows = append(windows, w)
	}
	return windows, rows.Err()
}

func (s *SQLStore) Record(status Status) error {
	if err := validate(status); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), operationTimeout)
	defer cancel()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		doc, err := loadQuota(ctx, tx)
		if err != nil && !errors.Is(err, ErrUnreadable) {
			return err
		}
		if errors.Is(err, ErrUnreadable) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM quota_status`); err != nil {
				return err
			}
		}
		next := doc.withStatus(status)
		for _, group := range []struct {
			carried bool
			items   []Status
		}{{false, next.Statuses}, {true, next.Carried}} {
			if _, err := tx.ExecContext(ctx, `UPDATE quota_status SET position=position+? WHERE carried=?`,
				len(group.items), group.carried); err != nil {
				return err
			}
			for pos, item := range group.items {
				if sameAccount(item, status) {
					if err := putStatus(ctx, tx, group.carried, pos, item); err != nil {
						return err
					}
				} else if _, err := tx.ExecContext(ctx, `UPDATE quota_status SET position=?
					WHERE carried=? AND provider=? AND auth=? AND binding=?`, pos, group.carried,
					item.Provider, item.Auth, item.BindingID); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM quota_status WHERE carried=? AND position>=?`, group.carried, len(group.items)); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.mu.Lock()
		close(s.changed)
		s.changed = make(chan struct{})
		s.mu.Unlock()
	}
	return err
}

func putStatus(ctx context.Context, tx *sql.Tx, carried bool, pos int, s Status) error {
	return storeStatus(ctx, tx, true, carried, pos, s)
}

func storeStatus(ctx context.Context, tx *sql.Tx, replace, carried bool, pos int, s Status) error {
	stamp, err := s.ObservedAt.MarshalText()
	if err != nil {
		return err
	}
	insert := "INSERT"
	if replace {
		insert = "INSERT OR REPLACE"
	}
	res, err := tx.ExecContext(ctx, insert+` INTO quota_status(carried,position,provider,auth,binding,observed_at,source)
		VALUES (?,?,?,?,?,?,?)`, carried, pos, s.Provider, s.Auth, s.BindingID, string(stamp), s.Source)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for n, w := range s.Windows {
		var reset []byte
		if w.ResetAt != nil {
			reset, err = w.ResetAt.MarshalText()
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO quota_window(status,position,name,used_percent,minutes,reset_at)
			VALUES (?,?,?,?,?,?)`, id, n, w.Name, w.UsedPercent, w.Minutes, string(reset)); err != nil {
			return err
		}
	}
	return nil
}
