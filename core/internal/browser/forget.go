package browser

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

var errBrowserBusy = errors.New("the browser is busy with another task")

func lockBrowserRoot(root string) (*os.File, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = errBrowserBusy
		}
		return nil, errors.Join(err, dir.Close())
	}
	return dir, nil
}

func (m *Manager) Forget() (err error) {
	dir, err := lockBrowserRoot(m.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	path := filepath.Join(m.root, "biv")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("the Biv browser profile is not a directory")
	}
	unlock, err := lockProfile(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	return os.RemoveAll(path)
}
