package authflow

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
type Legacy struct{ data *diskData }

var ErrImportConflict = errors.New("authflow import conflict")

func ReadLegacy(path string) (Legacy, LegacyReport, error) {
	if !filepath.IsAbs(path) || filepath.Dir(path) == string(filepath.Separator) {
		return Legacy{}, legacyio.NewReport(), ErrUnsafeStore
	}
	return ReadLegacySource(legacyio.Named(path))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	raw, err := source.Read(&r, maxBytes, func(i os.FileInfo) error {
		if !privateInfo(i, false) {
			return ErrUnsafeStore
		}
		return nil
	}, func(i os.FileInfo) error {
		if !privateInfo(i, true) {
			return ErrUnsafeStore
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		r.Missing = true
		return Legacy{}, r, nil
	}
	if errors.Is(err, legacyio.ErrSize) {
		return Legacy{}, r, ErrRecovery
	}
	if err != nil {
		return Legacy{}, r, errors.Join(ErrUnsafeStore, err)
	}
	d, err := decodeEnvelope(raw)
	if err != nil {
		return Legacy{}, r, err
	}
	r.Counts["logins"] = len(d.Records)
	for _, v := range d.Records {
		r.Counts["events"] += len(v.Events)
	}
	return Legacy{&d}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (*diskData, bool, error) {
	d, gen, err := readMetadata(ctx, tx)
	if gen == 0 || err != nil {
		return nil, gen == 0, err
	}
	return &d, false, nil
}
func insertLegacy(ctx context.Context, tx *sql.Tx, d diskData) error {
	if err := checkMetadata(d); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE authflow_state SET generation=1 WHERE version=1 AND generation=0"); err != nil {
		return err
	}
	return insertMetadataRows(ctx, tx, d)
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	if err := checkMetadata(*l.data); err != nil {
		return err
	}
	if err := sqlite.MigrateSet(ctx, db, "authflow", migrations); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "authflow", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	return legacyio.CompareSnapshot(ctx, db, "authflow", l.data, legacySQL)
}
