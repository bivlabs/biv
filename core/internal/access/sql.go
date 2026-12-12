package access

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed 0001_access.sql
var migrations embed.FS

type sqlStore struct {
	db         *sqlite.DB
	envelope   *controlStore
	generation int64
}

func OpenSQL(ctx context.Context, db *sqlite.DB, config Config) (*Manager, error) {
	if db == nil || config.Vault == nil {
		return nil, provider.ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := openStore(config.Directory)
	if err != nil {
		return nil, err
	}
	_, exists, err := file.readEnvelope()
	if err != nil {
		return nil, errors.Join(ErrRecoveryRequired, err, file.close())
	}
	if !exists {
		return nil, errors.Join(fmt.Errorf("missing access signing envelope %s: %w", stateFile, ErrRecoveryRequired), file.close())
	}
	if err := sqlite.MigrateSet(ctx, db, "access", migrations); err != nil {
		return nil, errors.Join(err, file.close())
	}
	store := &sqlStore{db: db, envelope: file}
	return openManager(ctx, config, store, file.fingerprint)
}

func (s *sqlStore) close() error { return s.envelope.close() }

func checkMetadata(data controlData) error {
	if !validMetadata(data) {
		return ErrRecoveryRequired
	}
	raw, err := json.Marshal(controlFile{Version: 1, controlData: data})
	if err != nil || len(raw)+64 > maxStateSize {
		return ErrStateFull
	}
	return nil
}

func (s *sqlStore) load() (controlData, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var data controlData
	var g int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error { var err error; data, g, err = readMetadata(ctx, tx); return err })
	if err != nil {
		return controlData{}, false, errors.Join(ErrRecoveryRequired, err)
	}
	s.generation = g
	return data, g != 0, nil
}

func (s *sqlStore) save(data controlData) error {
	if err := checkMetadata(data); err != nil {
		return err
	}
	if err := s.envelope.checkEnvelope(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var next int64
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE access_state SET generation=generation+1 WHERE version=1 AND generation=?`, s.generation)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrRecoveryRequired
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM access_route`); err != nil {
			return err
		}
		if err := insertMetadataRows(ctx, tx, data); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT generation FROM access_state WHERE version=1`).Scan(&next)
	})
	if err != nil {
		return errors.Join(ErrRecoveryRequired, err)
	}
	s.generation = next
	return nil
}

func stamp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format(time.RFC3339Nano)
}

func readStamp(s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, *s)
	return &t, err
}

func readRoutes(ctx context.Context, tx *sql.Tx, d controlData) error {
	rows, err := tx.QueryContext(ctx, `SELECT route,provider,mode,configured,binding_id,revision,auth_state,expires_at,last_verified_at,pending,managed FROM access_route`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var r routeState
		v := &r.Snapshot
		var expiry, verified *string
		if err := rows.Scan(&k, &v.Provider, &v.Mode, &v.Configured, &v.BindingID, &v.Revision, &v.AuthState, &expiry, &verified, &r.Pending, &r.Managed); err != nil {
			return err
		}
		if v.ExpiresAt, err = readStamp(expiry); err != nil {
			return err
		}
		if v.LastVerifiedAt, err = readStamp(verified); err != nil {
			return err
		}
		d.Routes[k] = r
		if len(d.Routes) > 4 {
			return ErrRecoveryRequired
		}
	}
	return rows.Err()
}

func readRequests(ctx context.Context, tx *sql.Tx, d controlData) error {
	rows, err := tx.QueryContext(ctx, `SELECT request_id, route, fingerprint FROM access_request`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r requestRecord
		if err := rows.Scan(&id, &r.Route, &r.Fingerprint); err != nil {
			return err
		}
		d.Requests[id] = r
		if len(d.Requests) > maxRequests {
			return ErrRecoveryRequired
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	receipts, err := tx.QueryContext(ctx, `SELECT request_id, operation, binding_id, revision,
        expires_at, last_verified_at FROM access_receipt`)
	if err != nil {
		return err
	}
	defer receipts.Close()
	for receipts.Next() {
		r := Receipt{ProviderRevocation: "not_performed"}
		v := &r.Snapshot
		var expiry, verified *string
		if err := receipts.Scan(&r.RequestID, &r.Operation, &v.BindingID, &v.Revision, &expiry, &verified); err != nil {
			return err
		}
		request, ok := d.Requests[r.RequestID]
		if !ok {
			return ErrRecoveryRequired
		}
		route := d.Routes[request.Route].Snapshot
		v.Provider, v.Mode = route.Provider, route.Mode
		v.Configured, v.AuthState = r.Operation == Set, NotConfigured
		if v.Configured {
			v.AuthState = Unverified
		}
		if v.ExpiresAt, err = readStamp(expiry); err != nil {
			return err
		}
		if v.LastVerifiedAt, err = readStamp(verified); err != nil {
			return err
		}
		request.Receipt = &r
		d.Requests[r.RequestID] = request
	}
	return receipts.Err()
}

func insertMetadataRows(ctx context.Context, tx *sql.Tx, data controlData) error {
	for key, state := range data.Routes {
		v := state.Snapshot
		if _, err := tx.ExecContext(ctx, `INSERT INTO access_route
                (route,provider,mode,configured,binding_id,revision,auth_state,expires_at,last_verified_at,pending,managed)
                VALUES(?,?,?,?,?,?,?,?,?,?,?)`, key, v.Provider, v.Mode, v.Configured, v.BindingID,
			strconv.FormatUint(v.Revision, 10), v.AuthState, stamp(v.ExpiresAt), stamp(v.LastVerifiedAt),
			state.Pending, state.Managed); err != nil {
			return err
		}
	}
	for id, r := range data.Requests {
		if _, err := tx.ExecContext(ctx, `INSERT INTO access_request(request_id,route,fingerprint) VALUES(?,?,?)`, id, r.Route, r.Fingerprint); err != nil {
			return err
		}
		if receipt := r.Receipt; receipt != nil {
			v := receipt.Snapshot
			if _, err := tx.ExecContext(ctx, `INSERT INTO access_receipt
                    (request_id,operation,binding_id,revision,expires_at,last_verified_at) VALUES(?,?,?,?,?,?)`,
				id, receipt.Operation, v.BindingID, strconv.FormatUint(v.Revision, 10),
				stamp(v.ExpiresAt), stamp(v.LastVerifiedAt)); err != nil {
				return err
			}
		}
	}
	return nil
}

func readMetadata(ctx context.Context, tx *sql.Tx) (controlData, int64, error) {
	var g int64
	data := controlData{Routes: make(map[string]routeState), Requests: make(map[string]requestRecord)}
	err := func() error {
		if err := tx.QueryRowContext(ctx, `SELECT generation FROM access_state WHERE version=1`).Scan(&g); err != nil {
			return err
		}
		if err := readRoutes(ctx, tx, data); err != nil {
			return err
		}
		if err := readRequests(ctx, tx, data); err != nil {
			return err
		}
		if g == 0 && len(data.Routes) == 0 && len(data.Requests) == 0 {
			return nil
		}
		if g <= 0 {
			return ErrRecoveryRequired
		}
		return checkMetadata(data)
	}()
	return data, g, err
}
