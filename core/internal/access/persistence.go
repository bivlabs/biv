package access

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	ProfileDirectory = "auth-control"
	ProfileFile      = ProfileDirectory + "/" + stateFile
	stateFile        = "auth-state.json"
	maxStateSize     = 4 << 20
	maxRequests      = 4096
)

type metadataStore interface {
	load() (controlData, bool, error)
	save(controlData) error
	close() error
}

type controlFile struct {
	Version int    `json:"version"`
	Key     string `json:"key"`
	controlData
}

type controlData struct {
	Routes   map[string]routeState    `json:"routes"`
	Requests map[string]requestRecord `json:"requests"`
}

type routeState struct {
	Snapshot Snapshot `json:"snapshot"`
	Pending  bool     `json:"pending"`
	Managed  bool     `json:"managed"`
}

type requestRecord struct {
	Fingerprint string   `json:"fingerprint"`
	Route       string   `json:"route"`
	Receipt     *Receipt `json:"receipt,omitempty"`
}

type controlStore struct {
	key    signingKey
	root   *os.Root
	lock   *os.File
	digest [32]byte
	exists bool
}

func (s *controlStore) fingerprint(input ChangeInput) (string, error) {
	return s.key.fingerprint(input)
}

func randomID() string {
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(id[:])
}

func privateInfo(info fs.FileInfo, directory bool) error {
	perm := fs.FileMode(0600)
	if directory {
		perm = 0700
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm() != perm ||
		info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 ||
		(directory && !info.IsDir()) ||
		(!directory && (!info.Mode().IsRegular() || stat.Nlink != 1)) {
		return ErrUnsafeStore
	}
	return nil
}

func openPrivate(root *os.Root, name string, flags int) (*os.File, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || flags&os.O_CREATE == 0 {
			return nil, err
		}
		flags |= os.O_EXCL
	} else if err := privateInfo(entry, false); err != nil {
		return nil, err
	}
	f, err := root.OpenFile(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		err = privateInfo(info, false)
	}
	if err == nil && entry != nil && !os.SameFile(entry, info) {
		err = ErrUnsafeStore
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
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

func openStore(directory string) (_ *controlStore, err error) {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) == string(filepath.Separator) {
		return nil, ErrUnsafeStore
	}
	if err := os.Mkdir(directory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, ErrUnsafeStore
	}
	entry, err := os.Lstat(directory)
	if err != nil || privateInfo(entry, true) != nil {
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
	s := &controlStore{root: root}
	defer func() {
		if err != nil {
			_ = s.close()
		}
	}()
	info, err := root.Stat(".")
	if err != nil || privateInfo(info, true) != nil || !os.SameFile(entry, info) {
		return nil, ErrUnsafeStore
	}
	parent, err := os.Open(filepath.Dir(directory))
	if err != nil {
		return nil, ErrUnsafeStore
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return nil, ErrUnsafeStore
	}
	s.lock, err = openPrivate(root, ".auth-lock", os.O_CREATE|os.O_RDWR)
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

func (s *controlStore) close() error {
	var err error
	if s.lock != nil {
		err = s.lock.Close()
	}
	if s.root != nil {
		err = errors.Join(err, s.root.Close())
	}
	return err
}

func (s *controlStore) readEnvelope() (controlData, bool, error) {
	var data controlFile
	f, err := openPrivate(s.root, stateFile, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return controlData{}, false, nil
	}
	if err != nil {
		return controlData{}, false, ErrUnsafeStore
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxStateSize+1))
	err = errors.Join(readErr, f.Close())
	if err != nil || len(raw) > maxStateSize {
		return controlData{}, false, ErrRecoveryRequired
	}
	data, err = decodeEnvelope(raw)
	if err != nil {
		return controlData{}, false, err
	}

	if err := syncRoot(s.root); err != nil {
		return controlData{}, false, ErrRecoveryRequired
	}
	s.digest, s.exists = sha256.Sum256(raw), true
	s.key = signingKey(data.Key)
	return data.controlData, true, nil
}

func (s *controlStore) checkEnvelope() error {
	old, err := openPrivate(s.root, stateFile, os.O_RDONLY)
	if err == nil {
		prior, readErr := io.ReadAll(io.LimitReader(old, maxStateSize+1))
		err = errors.Join(readErr, old.Close())
		if err == nil && (!s.exists || len(prior) > maxStateSize || sha256.Sum256(prior) != s.digest) {
			return ErrRecoveryRequired
		}
	}
	if errors.Is(err, fs.ErrNotExist) && s.exists {
		return ErrRecoveryRequired
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ErrUnsafeStore
	}
	return nil
}

func (s *controlStore) createEnvelope(raw []byte) error {
	name := ".auth-" + randomID()
	f, err := openPrivate(s.root, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return ErrUnsafeStore
	}
	defer func() { _ = s.root.Remove(name) }()
	n, writeErr := f.Write(raw)
	if writeErr == nil && n != len(raw) {
		writeErr = io.ErrShortWrite
	}
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return ErrRecoveryRequired
	}
	if err := s.root.Link(name, stateFile); err != nil {
		return ErrRecoveryRequired
	}
	if err := s.root.Remove(name); err != nil {
		return ErrRecoveryRequired
	}
	if err := syncRoot(s.root); err != nil {
		return ErrRecoveryRequired
	}
	s.digest, s.exists = sha256.Sum256(raw), true
	return nil
}

func decodeEnvelope(raw []byte) (controlFile, error) {
	var data controlFile
	if json.Unmarshal(raw, &data) != nil {
		return controlFile{}, ErrRecoveryRequired
	}
	canonical, err := json.Marshal(data)
	if err != nil || !bytes.Equal(raw, canonical) || !validControlData(data) {
		return controlFile{}, ErrRecoveryRequired
	}
	return data, nil
}
