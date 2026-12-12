package drafts

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed *.sql
var migrations embed.FS

type SQLiteStore struct{ db *sqlite.DB }

var _ Saver = (*SQLiteStore)(nil)

func OpenSQLite(ctx context.Context, db *sqlite.DB) (*SQLiteStore, error) {
	if err := sqlite.MigrateSet(ctx, db, "drafts", migrations); err != nil {
		return nil, err
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) Get(ctx context.Context, key Key) (Record, error) {
	if err := key.Validate(); err != nil {
		return Record{}, err
	}
	var record Record
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		record, err = readCurrent(ctx, tx, key)
		return err
	})
	if err != nil {
		return Record{}, err
	}
	return record, nil
}

func (s *SQLiteStore) Put(ctx context.Context, change Change) (Receipt, error) {
	edit, err := prepare(change)
	if err != nil {
		return Receipt{}, err
	}
	var receipt Receipt
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		prior := savedReceipt{Receipt: Receipt{Key: change.Key, RequestID: change.RequestID}}
		var stamp string
		err := tx.QueryRowContext(ctx, `SELECT revision, updated_at, digest FROM drafts_receipts
			WHERE workspace = ? AND session_id = ? AND request_id = ?`, change.Workspace, change.SessionID,
			change.RequestID).Scan(&prior.Revision, &stamp, &prior.Digest)
		if err == nil {
			if prior.UpdatedAt, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
				return err
			}
			receipt, err = edit.replay(prior)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		current, err := readCurrent(ctx, tx, change.Key)
		if err != nil {
			return err
		}
		next, saved, err := edit.next(current)
		if err != nil {
			return err
		}
		if !current.active() && next.active() {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM drafts_current WHERE active = 1`).Scan(&count); err != nil {
				return err
			}
			if err := checkCapacity(count); err != nil {
				return err
			}
		}
		if err := writeCurrent(ctx, tx, next); err != nil {
			return err
		}
		if err := appendReceipt(ctx, tx, saved); err != nil {
			return err
		}
		receipt = saved.Receipt
		return nil
	})
	if err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}

func readCurrent(ctx context.Context, tx *sql.Tx, key Key) (Record, error) {
	r := Record{Key: key}
	var refs, intent, stamp string
	err := tx.QueryRowContext(ctx, `SELECT text, images, intent, revision, updated_at FROM drafts_current
		WHERE workspace = ? AND session_id = ?`, key.Workspace, key.SessionID).Scan(&r.Text, &refs, &intent, &r.Revision, &stamp)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{Key: key}, nil
	}
	if err != nil {
		return Record{}, err
	}
	if refs != "" {
		if err := json.Unmarshal([]byte(refs), &r.Images); err != nil {
			return Record{}, err
		}
	}
	if intent != "" {
		if err := json.Unmarshal([]byte(intent), &r.Intent); err != nil {
			return Record{}, err
		}
	}
	r.UpdatedAt, err = time.Parse(time.RFC3339Nano, stamp)
	return r, err
}

func writeCurrent(ctx context.Context, tx *sql.Tx, r Record) error {
	var refs, intent []byte
	var err error
	if r.Images != nil {
		refs, err = json.Marshal(r.Images)
		if err != nil {
			return err
		}
	}
	if r.Intent != nil {
		intent, err = json.Marshal(r.Intent)
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO drafts_current
		(workspace, session_id, text, images, intent, revision, updated_at, active) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(workspace, session_id) DO UPDATE SET text = excluded.text, images = excluded.images,
		intent = excluded.intent, revision = excluded.revision, updated_at = excluded.updated_at, active = excluded.active`,
		r.Workspace, r.SessionID, r.Text, string(refs), string(intent), strconv.FormatUint(r.Revision, 10),
		r.UpdatedAt.Format(time.RFC3339Nano), r.active())
	return err
}

func appendReceipt(ctx context.Context, tx *sql.Tx, saved savedReceipt) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO drafts_receipts
		(workspace, session_id, request_id, revision, updated_at, digest) VALUES (?, ?, ?, ?, ?, ?)`,
		saved.Workspace, saved.SessionID, saved.RequestID, strconv.FormatUint(saved.Revision, 10),
		saved.UpdatedAt.Format(time.RFC3339Nano), saved.Digest)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM drafts_receipts WHERE sequence IN (
		SELECT sequence FROM drafts_receipts WHERE workspace = ? AND session_id = ?
		ORDER BY sequence DESC LIMIT -1 OFFSET ?)`, saved.Workspace, saved.SessionID, maxReceipts)
	return err
}
