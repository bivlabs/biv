package cli

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
)

func seedSetupLanguage(ctx context.Context, dir, language string) (err error) {
	lock, err := preparationLock(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	p, ok, err := storagemigrate.ReadPointer(dir)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("missing active storage generation")
	}
	db, err := openActiveDB(ctx, filepath.Join(dir, "storage", p.Generation, "state.sqlite"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	store, err := modelroster.OpenSQL(ctx, db)
	if err != nil {
		return err
	}
	return store.SeedLanguage(ctx, language)
}
