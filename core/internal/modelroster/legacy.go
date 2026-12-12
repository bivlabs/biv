package modelroster

import (
	"context"
	"database/sql"
	"errors"
	"os"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type LegacyReport = legacyio.Report
type Legacy struct{ data *snapshot }

var ErrImportConflict = errors.New("modelroster import conflict")

type snapshot struct {
	Models  Document
	Default *Default
	Slots   []Slot
}

func ReadLegacy(dir string) (Legacy, LegacyReport, error) {
	return ReadLegacySource(legacyio.Named(dir))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	f, _, err := source.Catalog(&r, 0)
	if err != nil {
		return Legacy{}, r, errors.Join(ErrConfiguration, err)
	}
	if r.Missing {
		return Legacy{}, r, nil
	}
	defer f.Close()
	d := snapshot{Slots: []Slot{}}
	raw, err := legacyio.ReadAt(f, stateFile, &r, maxDocumentBytes, nil)
	if err == nil {
		d.Models, err = decodeRoster(raw)
	}
	if err != nil {
		return Legacy{}, r, errors.Join(ErrConfiguration, err)
	}
	for _, name := range []string{defaultFile, slotsFile} {
		raw, err := legacyio.ReadAt(f, name, &r, maxDocumentBytes, nil)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			if name == defaultFile {
				d.Default, err = decodeDefault(raw)
			} else {
				d.Slots, err = decodeSlots(raw)
			}
		}
		if err != nil {
			return Legacy{}, r, errors.Join(ErrConfiguration, err)
		}
	}
	r.Counts["providers"] = len(d.Models.Providers)
	for _, m := range d.Models.Providers {
		r.Counts["models"] += len(m)
	}
	r.Counts["slots"] = len(d.Slots)
	if d.Default != nil {
		r.Counts["defaults"] = 1
	}
	return Legacy{&d}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (d snapshot, empty bool, err error) {
	d.Models, err = loadRoster(ctx, tx)
	if err != nil {
		return
	}
	d.Slots, err = loadSlots(ctx, tx)
	if err != nil {
		return
	}
	d.Default, err = loadDefault(ctx, tx)
	return d, equal(d.Models, Empty()) && len(d.Slots) == 0 && d.Default == nil, err
}

func insertLegacy(ctx context.Context, tx *sql.Tx, d snapshot) error {
	if err := insertModels(ctx, tx, d.Models); err != nil {
		return err
	}
	if p := d.Default; p != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO roster_default(id,provider,auth,model,effort) VALUES(1,?,?,?,?)`, p.Provider, p.Auth, p.Model, p.Effort); err != nil {
			return err
		}
	}
	return insertSlots(ctx, tx, d.Slots)
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	if err := sqlite.MigrateSet(ctx, db, "modelroster", migrations); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "modelroster", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	diff, err := legacyio.CompareSnapshot(ctx, db, "modelroster", l.data, legacySQL)
	if err != nil || len(diff) > 0 || l.data == nil {
		return diff, err
	}
	s := &SQLStore{db}
	var got snapshot
	got.Models, err = s.Get()
	if err != nil {
		return nil, err
	}
	got.Default, err = s.Default()
	if err != nil {
		return nil, err
	}
	got.Slots, err = s.Slots()
	if err != nil {
		return nil, err
	}
	return legacyio.Differences(l.data, got)
}
