package trust

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

type sqlStore struct{ db *sqlite.DB }

func OpenSQL(ctx context.Context, db *sqlite.DB) (Store, error) {
	scripts, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := sqlite.MigrateSet(ctx, db, "ext_trust", scripts); err != nil {
		return nil, err
	}
	return sqlStore{db}, nil
}

const selectRecords = `SELECT kind, origin, subject_id, fingerprint, decision, created_ns, updated_ns FROM ext_trust_records`

func scanRecord(row interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var created, updated int64
	err := row.Scan(&r.Kind, &r.Origin, &r.ID, &r.Fingerprint, &r.Decision, &created, &updated)
	if err != nil {
		return Record{}, err
	}
	r.CreatedAt = time.Unix(0, created).UTC()
	r.UpdatedAt = time.Unix(0, updated).UTC()
	return r, nil
}

func (s sqlStore) Get(ctx context.Context, subject Subject, current Fingerprint) (Record, Fingerprint, error) {
	if err := subject.validate(); err != nil {
		return Record{}, "", err
	}
	if !current.valid() {
		return Record{}, "", errors.New("invalid current extension fingerprint")
	}
	var stored Record
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		stored, err = scanRecord(tx.QueryRowContext(ctx, selectRecords+` WHERE kind=? AND origin=? AND subject_id=?`,
			subject.Kind, subject.Origin, subject.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return Record{}, "", err
	}
	if stored.Fingerprint != current {
		return Record{Subject: subject, Fingerprint: current, Decision: Undecided}, stored.Fingerprint, nil
	}
	return stored, stored.Fingerprint, nil
}

func (s sqlStore) Decide(ctx context.Context, subject Subject, previous, current Fingerprint, decision Decision) error {
	if err := subject.validate(); err != nil {
		return err
	}
	if !current.valid() || (previous != "" && !previous.valid()) {
		return errors.New("invalid extension fingerprint")
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		now := time.Now().UnixNano()
		var result sql.Result
		var err error
		if previous == "" {
			result, err = tx.ExecContext(ctx, `INSERT INTO ext_trust_records
				(kind, origin, subject_id, fingerprint, decision, created_ns, updated_ns)
				VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(kind, origin, subject_id) DO NOTHING`,
				subject.Kind, subject.Origin, subject.ID, current, decision, now, now)
		} else {
			result, err = tx.ExecContext(ctx, `UPDATE ext_trust_records SET fingerprint=?, decision=?, updated_ns=?
				WHERE kind=? AND origin=? AND subject_id=? AND fingerprint=?`,
				current, decision, now, subject.Kind, subject.Origin, subject.ID, previous)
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

func (s sqlStore) List(ctx context.Context) ([]Record, error) {
	var records []Record
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, selectRecords+` ORDER BY kind, origin, subject_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			record, err := scanRecord(rows)
			if err != nil {
				return err
			}
			records = append(records, record)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}
