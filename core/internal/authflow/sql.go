package authflow

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed 0001_authflow.sql
var migrations embed.FS

type sqlStore struct {
	db         *sqlite.DB
	owner      *store
	generation int64
}

func OpenSQL(ctx context.Context, db *sqlite.DB, config Config) (*Manager, error) {
	if config.Access == nil || db == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner, err := openStore(config.Directory)
	if err != nil {
		return nil, err
	}
	if err := sqlite.MigrateSet(ctx, db, "authflow", migrations); err != nil {
		return nil, errors.Join(err, owner.close())
	}
	s := &sqlStore{db: db, owner: owner}
	return openManager(ctx, config, s)
}

func (s *sqlStore) close() error { return s.owner.close() }

func checkMetadata(d diskData) error {
	if !validData(d) {
		return ErrRecovery
	}
	for _, r := range d.Records {
		if r.Request.OpenBrowser || r.Info.Browser != "" || r.Info.AuthorizationURL != "" {
			return ErrRecovery
		}
		for _, e := range r.Events {
			if e.Info.Browser != "" {
				return ErrRecovery
			}
		}
	}
	raw, err := json.Marshal(d)
	if err != nil || len(raw) > maxBytes {
		return ErrFull
	}
	return nil
}

func (s *sqlStore) load() (diskData, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var d diskData
	var gen int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error { var err error; d, gen, err = readMetadata(ctx, tx); return err })
	if err != nil {
		return diskData{}, errors.Join(ErrRecovery, err)
	}
	s.generation = gen
	return d, nil
}

func readLogins(ctx context.Context, tx *sql.Tx, d diskData) error {
	rows, err := tx.QueryContext(ctx, `SELECT login_id,client_id,request_id,provider,expected_revision,expires_at,sequence FROM authflow_login`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r record
		var expiry string
		if err := rows.Scan(&r.Info.LoginID, &r.ClientID, &r.Request.RequestID, &r.Request.Provider, &r.Request.ExpectedAuthRevision, &expiry, &r.Info.Sequence); err != nil {
			return err
		}
		r.Request.ClientID = r.ClientID
		r.Info.Provider = r.Request.Provider
		if r.Info.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiry); err != nil {
			return err
		}
		d.Records[r.Info.LoginID] = r
		if len(d.Records) > maxRecords {
			return ErrRecovery
		}
	}
	return rows.Err()
}

func readEvents(ctx context.Context, tx *sql.Tx, d diskData) error {
	rows, err := tx.QueryContext(ctx, `SELECT login_id,sequence,state,sanitized_error,binding_id,credential_expires_at FROM authflow_event ORDER BY login_id,sequence`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v Info
		var binding, expiry *string
		if err := rows.Scan(&v.LoginID, &v.Sequence, &v.State, &v.SanitizedError, &binding, &expiry); err != nil {
			return err
		}
		r, ok := d.Records[v.LoginID]
		if !ok || v.Sequence != uint64(len(r.Events)+1) || v.Sequence > r.Info.Sequence || v.Sequence > 5 {
			return ErrRecovery
		}
		v.Provider = r.Request.Provider
		v.ExpiresAt = r.Info.ExpiresAt
		if binding != nil {
			snap := access.Snapshot{Provider: v.Provider, Mode: provider.OAuth, Configured: true, BindingID: *binding, Revision: r.Request.ExpectedAuthRevision + 1, AuthState: access.Unverified}
			if expiry != nil {
				et, err := time.Parse(time.RFC3339Nano, *expiry)
				if err != nil {
					return err
				}
				snap.ExpiresAt = &et
			}
			v.Result = &access.Receipt{RequestID: changeID(v.LoginID), Operation: access.Set, Snapshot: snap, ProviderRevocation: "not_performed"}
		}
		r.Events = append(r.Events, Event{Sequence: v.Sequence, Info: v})
		if v.Sequence == r.Info.Sequence {
			r.Info = cloneInfo(v)
		}
		d.Records[v.LoginID] = r
	}
	return rows.Err()
}

func (s *sqlStore) save(d diskData) error {
	if err := checkMetadata(d); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var next int64
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE authflow_state SET generation=generation+1 WHERE version=? AND generation=?`, d.Version, s.generation)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrRecovery
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM authflow_login`); err != nil {
			return err
		}
		if err := insertMetadataRows(ctx, tx, d); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT generation FROM authflow_state WHERE version=1`).Scan(&next)
	})
	if err != nil {
		return errors.Join(ErrRecovery, err)
	}
	s.generation = next
	return nil
}

func insertMetadataRows(ctx context.Context, tx *sql.Tx, d diskData) error {
	for id, r := range d.Records {
		if _, err := tx.ExecContext(ctx, `INSERT INTO authflow_login
                (login_id,client_id,request_id,provider,expected_revision,expires_at,sequence) VALUES(?,?,?,?,?,?,?)`,
			id, r.ClientID, r.Request.RequestID, r.Request.Provider, strconv.FormatUint(r.Request.ExpectedAuthRevision, 10),
			r.Info.ExpiresAt.Format(time.RFC3339Nano), r.Info.Sequence); err != nil {
			return err
		}
		for _, e := range r.Events {
			var binding, expiry any
			if result := e.Info.Result; result != nil {
				binding = result.Snapshot.BindingID
				if t := result.Snapshot.ExpiresAt; t != nil {
					expiry = t.Format(time.RFC3339Nano)
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO authflow_event
                    (login_id,sequence,state,sanitized_error,binding_id,credential_expires_at) VALUES(?,?,?,?,?,?)`,
				id, e.Sequence, e.Info.State, e.Info.SanitizedError, binding, expiry); err != nil {
				return err
			}
		}
	}
	return nil
}

func readMetadata(ctx context.Context, tx *sql.Tx) (diskData, int64, error) {
	d := diskData{Records: make(map[string]record)}
	var gen int64
	err := func() error {
		if err := tx.QueryRowContext(ctx, `SELECT version,generation FROM authflow_state WHERE version=1`).Scan(&d.Version, &gen); err != nil {
			return err
		}
		if err := readLogins(ctx, tx, d); err != nil {
			return err
		}
		if err := readEvents(ctx, tx, d); err != nil {
			return err
		}
		if gen == 0 && len(d.Records) != 0 {
			return ErrRecovery
		}
		return checkMetadata(d)
	}()
	return d, gen, err
}
