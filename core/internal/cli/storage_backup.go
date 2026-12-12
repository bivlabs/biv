package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/storagemigrate"
)

func (s storageCommand) backup(ctx context.Context, folder string) (err error) {
	if folder == "" {
		return errUsage
	}
	if folder, err = filepath.Abs(folder); err != nil {
		return err
	}
	lock, err := takePreparationLock(ctx, s.directory, true, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	p, present, err := storagemigrate.ReadPointer(s.directory)
	if err != nil {
		return fmt.Errorf("storage-format: %w", err)
	}
	if !present {
		return errors.New("no active storage generation; start the runtime once")
	}
	db, err := openActiveDB(ctx, filepath.Join(s.directory, "storage", p.Generation, "state.sqlite"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	result, err := storagemigrate.ProfileBackup{Dir: s.directory, Folder: folder, Generation: p.Generation,
		DB: db, Schemas: activeSchemaVersions}.Run(ctx)
	if err != nil {
		return err
	}
	return s.print(result)
}
