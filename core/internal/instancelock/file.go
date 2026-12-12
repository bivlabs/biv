package instancelock

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func Guard(dir string, kind int) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), kind|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func Open(dir, name string, create bool) (*os.File, error) {
	path := filepath.Join(dir, name)
	const flags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, 0)
	if create && errors.Is(err, os.ErrNotExist) {
		guard, e := Guard(dir, syscall.LOCK_SH)
		if e != nil {
			return nil, e
		}
		defer guard.Close()
		f, err = os.OpenFile(path, flags|os.O_CREATE, 0600)
	}
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = os.ErrInvalid
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}
