package claudecode

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type LegacyReport = legacyio.Report
type Legacy struct{ data *Settings }

var ErrImportConflict = errors.New("route setting import conflict")

func ReadLegacy(path string) (Legacy, LegacyReport, error) {
	return ReadLegacySource(legacyio.Named(path))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	raw, err := source.Read(&r, 0, nil, nil)
	if errors.Is(err, os.ErrNotExist) {
		r.Missing = true
		return Legacy{}, r, nil
	}
	if err != nil {
		return Legacy{}, r, err
	}
	d, err := decodeSettings(raw, filepath.Dir(source.String()))
	if err != nil {
		return Legacy{}, r, err
	}
	r.Counts["settings"] = 1
	return Legacy{&d}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (*Settings, bool, error) {
	var s Settings
	var readable bool
	err := tx.QueryRowContext(ctx, `SELECT readable,enabled,executable FROM claudecode_setting WHERE id=1`).Scan(&readable, &s.Enabled, &s.Executable)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, true, nil
	}
	if err == nil && (!readable || s.Enabled && s.Executable == "") {
		err = errUnreadableSetting
	}
	return &s, false, err
}

func insertLegacy(ctx context.Context, tx *sql.Tx, d Settings) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO claudecode_setting VALUES(1,1,?,?)`, d.Enabled, d.Executable)
	return err
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	if err := sqlite.MigrateSet(ctx, db, "claudecode", migrations); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "claudecode", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	diff, err := legacyio.CompareSnapshot(ctx, db, "claudecode", l.data, legacySQL)
	if err != nil || len(diff) > 0 || l.data == nil {
		return diff, err
	}
	got, err := (&SQLStore{db}).Read(ctx)
	if err != nil {
		return nil, err
	}
	return legacyio.Differences(*l.data, got)
}
