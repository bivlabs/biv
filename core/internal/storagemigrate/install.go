package storagemigrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func Install(ctx context.Context, dir string, p Pointer, m Manifest, boundary func(context.Context, string) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	gen := p.Generation
	root := filepath.Join(dir, "storage")
	var err error
	if err = os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	storage, err := legacyio.OpenDir(root, nil)
	if err != nil {
		return err
	}
	if err := storage.Close(); err != nil {
		return err
	}
	if err = SyncDir(dir); err != nil {
		return err
	}
	stage := filepath.Join(root, ".stage-"+gen)
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	if err = BuildStorage(ctx, dir, filepath.Join(stage, "state.sqlite")); err != nil {
		return err
	}
	if err = SyncDir(stage); err != nil {
		return err
	}
	if err = boundary(ctx, "c"); err != nil {
		return err
	}
	if err = Recheck(dir, m); err != nil {
		return err
	}
	if err = boundary(ctx, "d"); err != nil {
		return err
	}
	if err = os.Rename(stage, filepath.Join(root, gen)); err != nil {
		return err
	}
	if err = SyncDir(root); err != nil {
		return err
	}
	if err = boundary(ctx, "e"); err != nil {
		return err
	}
	return publish(ctx, dir, p, boundary)
}

func publish(ctx context.Context, dir string, p Pointer, boundary func(context.Context, string) error) error {
	f, err := os.CreateTemp(dir, ".storage-format-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = boundary(ctx, "f"); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, "storage-format")); err != nil {
		return err
	}
	return SyncDir(dir)
}

func Integrity(ctx context.Context, db *sqlite.DB) error {
	return db.Read(ctx, func(tx *sql.Tx) error {
		var result string
		if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
			return err
		}
		if result != "ok" {
			return errors.New("SQLite integrity check failed")
		}
		return nil
	})
}

func BuildStorage(ctx context.Context, source, path string) (err error) {
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if _, err = Import(ctx, source, db); err != nil {
		return errors.New("legacy import failed")
	}
	diff, err := Compare(ctx, source, db)
	if err != nil || len(diff.Changes) != 0 {
		return errors.New("staged database differs from legacy sources")
	}
	if err = Integrity(ctx, db); err != nil {
		return err
	}
	return db.Checkpoint(ctx)
}
