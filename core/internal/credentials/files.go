package credentials

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/bivlabs/biv/core/internal/provider"
)

type operationError struct {
	operation string
	cause     error
}

func (e *operationError) Error() string { return e.operation + " failed" }
func (e *operationError) Unwrap() error { return e.cause }

func failure(operation string, err error) error {
	if err == nil {
		return nil
	}
	return &operationError{operation: operation, cause: err}
}

func closeInto(err *error, c io.Closer) {
	*err = errors.Join(*err, failure("close vault handle", c.Close()))
}

func checkPrivate(info fs.FileInfo, directory bool) error {
	perm := fs.FileMode(0600)
	if directory {
		perm = 0700
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm() != perm ||
		info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 ||
		(directory && !info.IsDir()) ||
		(!directory && (!info.Mode().IsRegular() || stat.Nlink != 1)) {
		return fmt.Errorf("vault requires private owned directories and regular files: %w", fs.ErrPermission)
	}
	return nil
}

func (v *Vault) open(create bool) (*os.Root, error) {
	if !filepath.IsAbs(v.dir) || filepath.Clean(v.dir) == string(filepath.Separator) {
		return nil, fmt.Errorf("vault requires an absolute app-data subdirectory: %w", provider.ErrInvalidInput)
	}
	dir := filepath.Clean(v.dir)
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, failure("create vault directory", err)
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, failure("inspect vault directory", err)
	}
	if err := checkPrivate(info, true); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, failure("resolve vault directory", err)
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, failure("open vault directory", err)
	}
	opened, err := root.Stat(".")
	if err == nil {
		err = checkPrivate(opened, true)
	}
	if err == nil && !os.SameFile(info, opened) {
		err = errors.New("vault directory changed while opening")
	}
	if err == nil && create {
		var parent *os.File
		parent, err = os.Open(filepath.Dir(canonical))
		if err == nil {
			err = errors.Join(parent.Sync(), parent.Close())
		}
	}
	if err != nil {
		return nil, failure("prepare private vault directory", errors.Join(err, root.Close()))
	}
	return root, nil
}

func privateFile(root *os.Root, name string, flags int) (*os.File, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || flags&os.O_CREATE == 0 {
			return nil, failure("inspect private vault file", err)
		}
		flags |= os.O_EXCL
	} else if err := checkPrivate(entry, false); err != nil {
		return nil, err
	}
	f, err := root.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, failure("open private vault file", err)
	}
	info, err := f.Stat()
	if err == nil {
		err = checkPrivate(info, false)
	}
	if err == nil && entry != nil && !os.SameFile(entry, info) {
		err = errors.New("vault file changed while opening")
	}
	if err != nil {
		return nil, errors.Join(err, failure("close rejected vault file", f.Close()))
	}
	return f, nil
}

func recordExists(root *os.Root, name string) (exists bool, err error) {
	f, err := privateFile(root, name, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer closeInto(&err, f)
	return true, nil
}

func lockVault(root *os.Root) (*os.File, error) {
	f, err := privateFile(root, ".lock", os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, failure("lock vault (another mutation may be active)", errors.Join(err, f.Close()))
	}
	return f, nil
}

func syncDirectory(root *os.Root) (err error) {
	f, err := root.Open(".")
	if err != nil {
		return failure("open vault directory for sync", err)
	}
	defer closeInto(&err, f)
	return failure("sync vault directory (mutation may already be visible)", f.Sync())
}
