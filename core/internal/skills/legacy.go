package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

const ProfileDirectory = "skills-catalog"
const stateFile = "state.json"

const initializedContent = "skills-catalog-v1\n"

type LegacyReport = legacyio.Report
type Legacy struct{ data *snapshot }

var ErrImportConflict = errors.New("skills import conflict")

type snapshot struct {
	State   configuration
	Folders *folderDecisions
}

func ReadLegacy(dir string) (Legacy, LegacyReport, error) {
	return ReadLegacySource(legacyio.Named(dir))
}

func ReadLegacySource(source legacyio.Path) (Legacy, LegacyReport, error) {
	r := legacyio.NewReport()
	f, marker, err := source.Catalog(&r, int64(len(initializedContent)))
	if err != nil {
		return Legacy{}, r, errors.Join(ErrConfiguration, err)
	}
	if r.Missing {
		return Legacy{}, r, nil
	}
	defer f.Close()
	if string(marker) != initializedContent {
		return Legacy{}, r, ErrConfiguration
	}
	d := snapshot{}
	raw, err := legacyio.ReadAt(f, stateFile, &r, maxConfigurationBytes, nil)
	if err == nil {
		d.State, err = decodeConfiguration(raw)
	}
	if err != nil {
		return Legacy{}, r, errors.Join(ErrConfiguration, err)
	}
	raw, err = legacyio.ReadAt(f, foldersFile, &r, maxConfigurationBytes, nil)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return Legacy{}, r, errors.Join(ErrConfiguration, err)
		}
		folders, err := decodeFolderDecisions(raw)
		if err != nil {
			return Legacy{}, r, err
		}
		d.Folders = &folders
		r.Counts["folders"] = len(folders.Folders)
	}
	r.Counts["workspaces"] = len(d.State.Workspaces)
	r.Counts["packs"] = len(d.State.Packs)
	for _, ws := range d.State.Workspaces {
		r.Counts["roots"] += len(ws.Roots)
		r.Counts["receipts"] += len(ws.Receipts)
	}
	return Legacy{&d}, r, nil
}

func legacySQL(ctx context.Context, tx *sql.Tx) (d snapshot, empty bool, err error) {
	d.State, err = loadConfiguration(ctx, tx)
	if err != nil {
		return
	}
	raw, err := loadDocument(ctx, tx, "folders")
	if err != nil {
		return
	}
	if raw.Valid {
		v, e := decodeFolderDecisions([]byte(raw.String))
		if e != nil {
			return d, false, e
		}
		d.Folders = &v
	}
	return d, len(d.State.Workspaces)+len(d.State.Packs) == 0 && d.Folders == nil, nil
}

func insertLegacy(ctx context.Context, tx *sql.Tx, d snapshot) error {
	b, e := encodeConfiguration(d.State)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE skills_catalog SET body=? WHERE name='state'`, string(b)); e != nil {
		return e
	}
	if d.Folders != nil {
		b, e = json.Marshal(d.Folders)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO skills_catalog(name,body) VALUES('folders',?)`, string(b))
	}
	return e
}

func ImportLegacy(ctx context.Context, db *sqlite.DB, l Legacy) error {
	if l.data == nil {
		return nil
	}
	scripts, err := fs.Sub(catalogMigrations, "migrations")
	if err != nil {
		return err
	}
	if err := sqlite.MigrateSet(ctx, db, "skills", scripts); err != nil {
		return err
	}
	return legacyio.ImportSnapshot(ctx, db, "skills", l.data, ErrImportConflict, legacySQL, insertLegacy)
}

func CompareLegacy(ctx context.Context, db *sqlite.DB, l Legacy) ([]legacyio.Difference, error) {
	diff, err := legacyio.CompareSnapshot(ctx, db, "skills", l.data, legacySQL)
	if err != nil || len(diff) > 0 || l.data == nil {
		return diff, err
	}
	packs, err := (Catalog{store: sqlConfig{db}}).PackRoots()
	if err != nil {
		return nil, err
	}
	return legacyio.Differences(append([]string{}, l.data.State.Packs...), packs)
}
