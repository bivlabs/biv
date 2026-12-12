package consent

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Kind string
type Decision string

const (
	Site Kind = "site"
	App  Kind = "app"

	Allow Decision = "allow"
	Deny  Decision = "deny"
)

type Subject struct {
	Kind Kind
	ID   string
}

type Record struct {
	Subject
	Decision  Decision
	CreatedAt time.Time
	UpdatedAt time.Time
}

var ErrConflict = errors.New("consent changed since it was read")

type Store struct{ db *sqlite.DB }

func OpenSQL(ctx context.Context, db *sqlite.DB) (*Store, error) {
	scripts, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := sqlite.MigrateSet(ctx, db, "consent", scripts); err != nil {
		return nil, err
	}
	return &Store{db}, nil
}

func (s Subject) validate() error {
	if (s.Kind != App && s.Kind != Site) || strings.TrimSpace(s.ID) == "" || strings.ContainsRune(s.ID, 0) {
		return errors.New("invalid consent subject")
	}
	return nil
}

func (s *Store) Get(ctx context.Context, subject Subject) (Record, error) {
	if err := subject.validate(); err != nil {
		return Record{}, err
	}
	r := Record{Subject: subject}
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var created, updated int64
		err := tx.QueryRowContext(ctx, `SELECT decision, created_at, updated_at FROM consent WHERE kind=? AND subject=?`,
			subject.Kind, subject.ID).Scan(&r.Decision, &created, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil {
			r.CreatedAt, r.UpdatedAt = time.Unix(0, created).UTC(), time.Unix(0, updated).UTC()
		}
		return err
	})
	return r, err
}

func (s *Store) Set(ctx context.Context, previous Record, decision Decision) error {
	if err := previous.Subject.validate(); err != nil {
		return err
	}
	if decision != Allow && decision != Deny {
		return errors.New("invalid consent decision")
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		now := time.Now().UnixNano()
		var result sql.Result
		var err error
		if previous.UpdatedAt.IsZero() {
			result, err = tx.ExecContext(ctx, `INSERT INTO consent(kind, subject, decision, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?) ON CONFLICT(kind, subject) DO NOTHING`, previous.Kind, previous.ID, decision, now, now)
		} else {
			result, err = tx.ExecContext(ctx, `UPDATE consent SET decision=?, updated_at=max(?, updated_at+1)
				WHERE kind=? AND subject=? AND updated_at=?`, decision, now, previous.Kind, previous.ID, previous.UpdatedAt.UnixNano())
		}
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return ErrConflict
		}
		return err
	})
}
