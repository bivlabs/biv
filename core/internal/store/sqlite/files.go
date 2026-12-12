package sqlite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

func prepareFiles(path string) error {
	if err := checkPrivate(filepath.Dir(path), fs.ModeDir|0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	switch {
	case err == nil:
		if err := f.Close(); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrExist):
		return err
	}
	return checkFiles(path)
}

func checkFiles(path string) error {
	if err := checkPrivate(path, 0600); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := checkPrivate(path+suffix, 0600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func CheckPrivateFiles(path string) error {
	if err := checkPrivate(filepath.Dir(path), fs.ModeDir|0700); err != nil {
		return err
	}
	return checkFiles(path)
}

func checkPrivate(path string, mode fs.FileMode) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode() != mode || !privatelyOwned(fi) {
		return fmt.Errorf("%s: require privately owned %s (mode %04o): %w", path, mode.Type(), mode.Perm(), fs.ErrPermission)
	}
	return nil
}
