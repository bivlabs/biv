package access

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
type Legacy struct{ data *controlData }

var ErrImportConflict = errors.New("access import conflict")

func ReadLegacy(path string) (Legacy, LegacyReport, error) {
	if !filepath.IsAbs(path) || filepath.Dir(path) == string(filepath.Separator) {
		return Legacy{}, legacyio.NewReport(), ErrUnsafeStore
	}
	return ReadLegacySource(legacyio.Named(path))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	raw, err := source.Read(&r, maxStateSize, func(i os.FileInfo) error { return privateInfo(i, false) }, func(i os.FileInfo) error { return privateInfo(i, true) })
	if errors.Is(err, os.ErrNotExist) {
		r.Missing = true
		return Legacy{}, r, nil
	}
	if errors.Is(err, legacyio.ErrSize) {
		return Legacy{}, r, ErrRecoveryRequired
	}
	if err != nil {
		return Legacy{}, r, errors.Join(ErrUnsafeStore, err)
	}
	d, err := decodeEnvelope(raw)
	if err != nil {
		return Legacy{}, r, err
	}
	r.Counts["routes"] = len(d.Routes)
	r.Counts["requests"] = len(d.Requests)
	for _, v := range d.Requests {
		if v.Receipt != nil {
			r.Counts["receipts"]++
		}
	}
	metadata := d.controlData
	return Legacy{&metadata}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (*controlData, bool, error) {
	d, gen, err := readMetadata(ctx, tx)
	if gen == 0 || err != nil {
		return nil, gen == 0, err
	}
	return &d, false, nil
}
func insertLegacy(ctx context.Context, tx *sql.Tx, d controlData) error {
	if err := checkMetadata(d); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE access_state SET generation=1 WHERE version=1 AND generation=0"); err != nil {
		return err
	}
	return insertMetadataRows(ctx, tx, d)
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	if err := sqlite.MigrateSet(ctx, db, "access", migrations); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "access", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	return legacyio.CompareSnapshot(ctx, db, "access", l.data, legacySQL)
}
