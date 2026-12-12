package runtimes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

type Manager struct {
	dataDir       string
	releases      map[string]release
	client        *http.Client
	gates         map[string]chan struct{}
	folders       map[string]folderRelease
	folderEntries int
	folderBytes   int64
}

func New(dataDir string) (*Manager, error) {
	if !filepath.IsAbs(dataDir) {
		return nil, errors.New("runtime data directory must be absolute")
	}
	m := &Manager{
		dataDir: filepath.Clean(dataDir), client: downloadClient(downloadHeaderWait, downloadIdleWait),
		releases: make(map[string]release), gates: make(map[string]chan struct{}),
		folders: make(map[string]folderRelease), folderEntries: maxFolderEntries, folderBytes: maxFolderBytes,
	}
	for key, pin := range pins {
		if key.os == runtime.GOOS && key.arch == runtime.GOARCH {
			m.releases[key.name] = pin
			m.gates[key.name] = make(chan struct{}, 1)
		}
	}
	for key, pin := range folderPins {
		if key.os == runtime.GOOS && key.arch == runtime.GOARCH {
			m.releases[key.name], m.folders[key.name] = pin.release, pin
			m.gates[key.name] = make(chan struct{}, 1)
		}
	}
	return m, nil
}

type Download struct{ Name, Version string }

func (m *Manager) Ensure(ctx context.Context, name string) (string, *Download, error) {
	return m.ensure(ctx, name, false)
}

func (m *Manager) Repair(ctx context.Context, name string) (string, *Download, error) {
	return m.ensure(ctx, name, true)
}

func (m *Manager) ensure(ctx context.Context, name string, repair bool) (string, *Download, error) {
	pin, ok := m.releases[name]
	if !ok {
		return "", nil, fmt.Errorf("no pinned runtime %q for %s/%s", name, runtime.GOOS, runtime.GOARCH)
	}
	gate := m.gates[name]
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return "", nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(m.dataDir, 0700); err != nil {
		return "", nil, err
	}
	parent := m.dataDir
	for _, part := range []string{"runtimes", name} {
		parent = filepath.Join(parent, part)
		if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", nil, err
		}
		if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
			return "", nil, fmt.Errorf("not a runtime directory: %s", parent)
		}
	}
	dest := filepath.Join(parent, pin.version)
	binary := filepath.Join(dest, name)
	folder, whole := m.folders[name]
	if whole {
		binary = filepath.Join(dest, filepath.FromSlash(pin.member))
	}
	var damaged os.FileInfo
	if ok, err := installed(dest, binary, pin.digest); ok || err != nil {
		if ok && (!repair || validMember(dest, binary)) {
			return binary, nil, nil
		}
		if !repair {
			return "", nil, err
		}
		damaged, err = os.Lstat(dest)
		if err != nil {
			return "", nil, err
		}
	}
	stage, err := os.MkdirTemp(parent, ".install-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "archive")
	if err := DownloadVerified(ctx, m.client, pin.url, pin.digest, maxArchive, archive); err != nil {
		return "", nil, err
	}
	executable := filepath.Join(stage, name)
	if whole {
		executable = filepath.Join(stage, filepath.FromSlash(pin.member))
		err = extractFolder(ctx, folder, archive, stage, m.folderEntries, m.folderBytes)
	} else if err = extract(ctx, pin, archive, executable); err == nil {
		err = os.Chmod(executable, 0700)
	}
	if err != nil {
		return "", nil, err
	}
	if err := os.Remove(archive); err != nil {
		return "", nil, err
	}
	member, err := fileHash(executable)
	if err != nil {
		return "", nil, err
	}
	if whole && member != folder.memberDigest {
		return "", nil, fmt.Errorf("runtime member does not match its pin: %s", pin.member)
	}
	if err := firstRun(ctx, executable, folder.firstRun); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, ".member"), []byte(member), 0600); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, ".complete"), []byte(pin.digest), 0600); err != nil {
		return "", nil, err
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if damaged != nil {
		_, markerErr := os.Lstat(filepath.Join(dest, ".member"))
		if ok, _ := installed(dest, binary, pin.digest); ok && os.IsNotExist(markerErr) {
			if have, err := fileHash(binary); err == nil && have == member {
				if err := os.Rename(filepath.Join(stage, ".member"), filepath.Join(dest, ".member")); err != nil {
					return "", nil, err
				}
				return binary, nil, nil
			}
		}
		if err := ReplaceDamaged(stage, dest, damaged); err != nil {
			return "", nil, err
		}
	} else {
		err = os.Rename(stage, dest)
	}
	if err != nil {
		if ok, inspectErr := installed(dest, binary, pin.digest); ok {
			return binary, nil, nil
		} else if inspectErr != nil {
			return "", nil, inspectErr
		}
		return "", nil, err
	}
	return binary, &Download{Name: name, Version: pin.version}, nil
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

func validMember(dir, binary string) bool {
	path := filepath.Join(dir, ".member")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != sha256.Size*2 {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	hash, err := fileHash(binary)
	return err == nil && hash == string(b)
}

func installed(dir, binary, digest string) (bool, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("invalid runtime directory: %s", dir)
	}
	marker := filepath.Join(dir, ".complete")
	info, err = os.Lstat(marker)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(digest)) {
		return false, fmt.Errorf("invalid runtime marker: %s", marker)
	}
	content, err := os.ReadFile(marker)
	if err != nil {
		return false, err
	}
	if string(content) != digest {
		return false, fmt.Errorf("runtime marker does not match pin: %s", marker)
	}
	info, err = os.Lstat(binary)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 || info.Size() == 0 {
		return false, fmt.Errorf("invalid runtime executable: %s", binary)
	}
	return true, nil
}

const maxArchive = 128 << 20

func DownloadVerified(ctx context.Context, client *http.Client, url, digest string, limit int64, path string) error {
	if ctx.Value(withoutDownloadKey{}) != nil {
		return ErrWouldDownload
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, sum), io.LimitReader(resp.Body, limit+1))
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return err
	}
	if n > limit {
		return errors.New("runtime archive exceeds size limit")
	}
	if hex.EncodeToString(sum.Sum(nil)) != digest {
		return fmt.Errorf("SHA-256 mismatch for %s", url)
	}
	return nil
}

func ReplaceDamaged(stage, dest string, observed os.FileInfo) error {
	parent := filepath.Dir(dest)
	lock, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	now, err := os.Lstat(dest)
	if err != nil || !os.SameFile(observed, now) {
		return errors.Join(errors.New("installation changed during repair"), err)
	}
	backup, err := os.MkdirTemp(parent, ".recovered-")
	if err != nil {
		return err
	}
	old := filepath.Join(backup, "original")
	if err := os.Rename(dest, old); err != nil {
		return errors.Join(err, os.Remove(backup))
	}
	if err := os.Rename(stage, dest); err != nil {
		if rollback := os.Rename(old, dest); rollback != nil {
			return errors.Join(err, rollback)
		}
		return errors.Join(err, os.Remove(backup))
	}
	return nil
}
