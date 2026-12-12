package quota

import (
	"context"
	"database/sql"
	"errors"
	"os"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type LegacyReport = legacyio.Report
type Legacy struct{ data *document }

var ErrImportConflict = errors.New("quota import conflict")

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
	d, err := decodeDocument(raw)
	if err != nil {
		return Legacy{}, r, err
	}
	r.Counts["statuses"] = len(d.Statuses)
	r.Counts["carried"] = len(d.Carried)
	for _, group := range [][]Status{d.Statuses, d.Carried} {
		for _, s := range group {
			r.Counts["windows"] += len(s.Windows)
		}
	}
	d.Version = 0
	if len(d.Statuses) == 0 {
		d.Statuses = nil
	}
	if len(d.Carried) == 0 {
		d.Carried = nil
	}
	return Legacy{&d}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (document, bool, error) {
	d, err := loadQuota(ctx, tx)
	return d, len(d.Statuses)+len(d.Carried) == 0, err
}

func insertLegacy(ctx context.Context, tx *sql.Tx, d document) error {
	for _, group := range []struct {
		carried bool
		items   []Status
	}{{false, d.Statuses}, {true, d.Carried}} {
		for i, s := range group.items {
			if err := storeStatus(ctx, tx, false, group.carried, i, s); err != nil {
				return err
			}
		}
	}
	return nil
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	if err := sqlite.MigrateSet(ctx, db, "quota", migrations); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "quota", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	diff, err := legacyio.CompareSnapshot(ctx, db, "quota", l.data, legacySQL)
	if err != nil || len(diff) > 0 || l.data == nil {
		return diff, err
	}
	s := &SQLStore{db: db}
	latest, err := s.List()
	if err != nil {
		return nil, err
	}
	routing, err := s.Routing()
	if err != nil {
		return nil, err
	}
	return legacyio.Differences(map[string][]Status{"list": l.data.Statuses, "routing": l.data.routing()}, map[string][]Status{"list": latest, "routing": routing})
}
