package authflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	ProfileDirectory = "auth-logins"
	ProfileFile      = ProfileDirectory + "/" + stateFile
	stateFile        = "logins.json"
	maxBytes         = 4 << 20
	maxRecords       = 512
)

type diskData struct {
	Version int               `json:"version"`
	Records map[string]record `json:"records"`
}

type metadataStore interface {
	load() (diskData, error)
	save(diskData) error
	close() error
}

type store struct {
	root *os.Root
	lock *os.File
}

func privateInfo(info fs.FileInfo, directory bool) bool {
	mode := fs.FileMode(0600)
	if directory {
		mode = 0700
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm() == mode &&
		info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) == 0 &&
		((directory && info.IsDir()) || (!directory && info.Mode().IsRegular() && stat.Nlink == 1))
}

func openPrivate(root *os.Root, name string, flags int) (*os.File, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || flags&os.O_CREATE == 0 {
			return nil, err
		}
		flags |= os.O_EXCL
	} else if !privateInfo(entry, false) {
		return nil, ErrUnsafeStore
	}
	f, err := root.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, ErrUnsafeStore
	}
	info, err := f.Stat()
	if err != nil || !privateInfo(info, false) || entry != nil && !os.SameFile(entry, info) {
		_ = f.Close()
		return nil, ErrUnsafeStore
	}
	return f, nil
}

func syncRoot(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func openStore(directory string) (_ *store, err error) {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) == string(filepath.Separator) {
		return nil, ErrUnsafeStore
	}
	if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, ErrUnsafeStore
	}
	entry, err := os.Lstat(directory)
	if err != nil || !privateInfo(entry, true) {
		return nil, ErrUnsafeStore
	}
	canonical, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, ErrUnsafeStore
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, ErrUnsafeStore
	}
	s := &store{root: root}
	defer func() {
		if err != nil {
			_ = s.close()
		}
	}()
	info, err := root.Stat(".")
	if err != nil || !privateInfo(info, true) || !os.SameFile(entry, info) {
		return nil, ErrUnsafeStore
	}
	parent, err := os.Open(filepath.Dir(directory))
	if err != nil {
		return nil, ErrUnsafeStore
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return nil, ErrUnsafeStore
	}
	s.lock, err = openPrivate(root, ".login-lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, ErrUnsafeStore
	}
	if err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, ErrStoreInUse
	}
	if err := syncRoot(root); err != nil {
		return nil, ErrUnsafeStore
	}
	return s, nil
}

func (s *store) close() error {
	var err error
	if s.lock != nil {
		err = s.lock.Close()
	}
	if s.root != nil {
		err = errors.Join(err, s.root.Close())
	}
	return err
}

func (m *Manager) persistLocked() error {
	if m.failed {
		return ErrRecovery
	}
	data := diskData{Version: 1, Records: make(map[string]record, len(m.transactions))}
	for id, t := range m.transactions {
		data.Records[id] = t.record
	}
	if err := m.store.save(data); err != nil {
		m.failed = true
		m.cancel()
		for _, t := range m.transactions {
			close(t.changed)
			t.changed = make(chan struct{})
		}
		return ErrRecovery
	}
	return nil
}

func decodeEnvelope(raw []byte) (diskData, error) {
	var data diskData
	if json.Unmarshal(raw, &data) != nil {
		return diskData{}, ErrRecovery
	}
	canonical, err := json.Marshal(data)
	if err != nil || !bytes.Equal(raw, canonical) || !validData(data) {
		return diskData{}, ErrRecovery
	}
	return data, nil
}
