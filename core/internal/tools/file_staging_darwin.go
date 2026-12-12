package tools

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const stageContainer = ".biv-staging"

type batchStage struct {
	dir, base, parent *os.File
	name              string
	createdBase       bool
}

func newBatchStage(root *os.File) (_ *batchStage, err error) {
	parent, err := fileAt(root, ".biv", unix.O_DIRECTORY)
	if errors.Is(err, os.ErrNotExist) {
		parent, err = fileAt(root, ".", unix.O_DIRECTORY)
	}
	if err != nil {
		return nil, err
	}
	s := &batchStage{parent: parent, name: rand.Text()}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close(false))
		}
	}()
	err = unix.Mkdirat(int(parent.Fd()), stageContainer, 0700)
	s.createdBase = err == nil
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	s.base, err = fileAt(parent, stageContainer, unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(s.base.Fd()), &st); err != nil {
		return nil, err
	}
	if st.Mode&0777 != 0700 || st.Uid != uint32(os.Geteuid()) {
		return nil, ErrPermission
	}
	if err = unix.Mkdirat(int(s.base.Fd()), s.name, 0700); err != nil {
		return nil, err
	}
	s.dir, err = fileAt(s.base, s.name, unix.O_DIRECTORY)
	if err != nil {
		return nil, errors.Join(err, unix.Unlinkat(int(s.base.Fd()), s.name, unix.AT_REMOVEDIR))
	}
	return s, nil
}

func (s *batchStage) close(recovery bool) error {
	var err error
	if s.dir != nil {
		if !recovery {
			err = unix.Unlinkat(int(s.base.Fd()), s.name, unix.AT_REMOVEDIR)
		}
		err = errors.Join(err, s.dir.Close())
	}
	if s.base != nil {
		err = errors.Join(err, s.base.Close())
	}
	if s.createdBase && !recovery {
		e := unix.Unlinkat(int(s.parent.Fd()), stageContainer, unix.AT_REMOVEDIR)
		if !errors.Is(e, unix.ENOTEMPTY) && !errors.Is(e, unix.ENOENT) {
			err = errors.Join(err, e)
		}
	}
	return errors.Join(err, s.parent.Close())
}

func renameExclusive(from *os.File, old string, to *os.File, name string) error {
	return unix.RenameatxNp(int(from.Fd()), old, int(to.Fd()), name, unix.RENAME_EXCL)
}

type batchEnd struct {
	dir  *os.File
	name string
	id   FileObject
}

func openBatchEnd(root *os.File, path string) (batchEnd, error) {
	f, err := fileAt(root, filepath.Dir(path), unix.O_DIRECTORY)
	if err != nil {
		return batchEnd{}, err
	}
	stat, err := fileStat(f)
	if err != nil {
		f.Close()
		return batchEnd{}, err
	}
	return batchEnd{f, filepath.Base(path), stat.FileObject}, nil
}

func (e batchEnd) absent() error {
	var st unix.Stat_t
	err := unix.Fstatat(int(e.dir.Fd()), e.name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		return os.ErrExist
	}
	return err
}
