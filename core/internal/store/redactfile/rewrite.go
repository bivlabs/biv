package redactfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func Rewrite(path string, writeLines func(*os.File) error, validate func(*os.File) (func() error, error), publish func() func() error) error {
	return writer{syncDir: syncParent}.rewrite(path, writeLines, validate, publish)
}

type writer struct{ syncDir func(string) error }

func (w writer) rewrite(path string, writeLines func(*os.File) error, validate func(*os.File) (func() error, error), publish func() func() error) error {
	temp := path + ".erasing"
	file, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(writeLines(file), file.Sync()); err != nil {
		return errors.Join(fmt.Errorf("rewrite run journal: %w", err), file.Close(), os.Remove(temp))
	}
	discard, err := validate(file)
	if err != nil {
		return errors.Join(fmt.Errorf("index erased run journal: %w", err), os.Remove(temp))
	}
	if err := os.Rename(temp, path); err != nil {
		return errors.Join(err, discard(), os.Remove(temp))
	}
	finish := publish()
	return errors.Join(w.syncDir(filepath.Dir(path)), finish())
}

func syncParent(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return nil
	}
	return errors.Join(dir.Sync(), dir.Close())
}
