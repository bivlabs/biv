package storagemigrate

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/bivlabs/biv/core/internal/instancelock"
	"github.com/bivlabs/biv/core/internal/store/legacyio"
)

func outside(base, path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("destination must be a clean absolute path")
	}
	st, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if st != nil && !st.IsDir() {
		return "", fmt.Errorf("%s must be a directory, not a link or file", path)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	resolved := filepath.Join(parent, filepath.Base(path))
	b, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(b, resolved)
	if err != nil {
		return "", err
	}
	if filepath.IsLocal(rel) {
		return "", fmt.Errorf("destination must be outside %s", base)
	}
	info, err := os.Stat(b)
	if err != nil {
		return "", err
	}
	for p := resolved; ; p = filepath.Dir(p) {
		i, err := os.Stat(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if i != nil && os.SameFile(info, i) {
			return "", fmt.Errorf("destination must be outside %s", base)
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return resolved, nil
}

func BackupDir(dir, path string) (string, error) {
	p, err := outside(dir, path)
	if err != nil {
		return "", err
	}
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return "", err
	}
	if st.Mode() != os.ModeDir|0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errors.New("backup directory must be owned by the current user and mode 0700")
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", errors.New("backup directory must be empty")
	}
	return p, nil
}

func writeManifest(dir string, data []byte) error {
	f, err := os.OpenFile(filepath.Join(dir, "manifest.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func Backup(dir, base, gen string, r Report) (Manifest, string, error) {
	var m Manifest
	if !ValidGeneration(gen) {
		return m, "", errors.New("unsafe backup generation")
	}
	base, err := BackupDir(dir, base)
	if err != nil {
		return m, "", err
	}
	if err = os.Mkdir(base, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return m, "", err
	}
	guard, err := instancelock.Guard(base, syscall.LOCK_EX)
	if err != nil {
		return m, "", fmt.Errorf("backup directory unavailable: %w", err)
	}
	defer guard.Close()
	if _, err = BackupDir(dir, base); err != nil {
		return m, "", err
	}
	if err = SyncDir(filepath.Dir(base)); err != nil {
		return m, "", err
	}
	dest := filepath.Join(base, gen)
	if err = os.Mkdir(dest, 0700); err != nil {
		return m, "", err
	}
	m, err = scan(dir, dest, r)
	if err != nil {
		return m, "", err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return m, "", err
	}
	data = append(data, '\n')
	if err = writeManifest(dest, data); err != nil {
		return m, "", err
	}
	if err = errors.Join(SyncDir(dest), SyncDir(base)); err != nil {
		return m, "", err
	}
	onDisk, raw, err := readManifest(dest)
	if err == nil {
		err = m.check(onDisk)
	}
	if err == nil {
		err = verifyFiles(dest, m)
	}
	return m, fmt.Sprintf("%x", sha256.Sum256(raw)), err
}

func readManifest(dir string) (Manifest, []byte, error) {
	var m Manifest
	b, err := legacyio.Named(filepath.Join(dir, "manifest.json")).Read(&legacyio.Report{}, 0, nil, nil)
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	return m, b, err
}

func verifyFiles(dir string, m Manifest) error {
	r, err := Plan(dir)
	if err != nil {
		return planFailure(r, err)
	}
	current, err := Inventory(dir, r)
	if err != nil {
		return err
	}
	return m.check(current)
}

func planFailure(r Report, err error) error {
	if len(r.Blocking) > 0 {
		return fmt.Errorf("%s: legacy validation failed", r.Blocking[0].Source)
	}
	return err
}

func Recheck(dir string, m Manifest) error { return verifyFiles(dir, m) }

func VerificationScratch(dir string) (string, error) {
	parent, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	if _, err = outside(dir, filepath.Join(parent, "biv-storage-verify")); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, "biv-storage-verify-")
}

func RestoreFiles(dir, backup, into string) error {
	backup, err := outside(dir, backup)
	if err != nil {
		return err
	}
	if _, err = outside(backup, dir); err != nil {
		return err
	}
	dest, err := outside(dir, into)
	if err != nil {
		return err
	}
	if _, err = outside(backup, dest); err != nil {
		return err
	}
	m, raw, err := readManifest(backup)
	if err != nil {
		return err
	}
	r, err := Plan(backup)
	if err != nil {
		return planFailure(r, err)
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	copied, err := scan(backup, dest, r)
	if err != nil {
		return err
	}
	if err = m.check(copied); err != nil {
		return err
	}
	if err = writeManifest(dest, raw); err != nil {
		return err
	}
	if err = SyncDir(dest); err != nil {
		return err
	}
	return verifyFiles(dest, m)
}
