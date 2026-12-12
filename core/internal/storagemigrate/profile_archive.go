package storagemigrate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	ProfileBackupFormat = 1
	backupManifestName  = "manifest.json"
	maxManifestBytes    = 16 << 20
)

var ErrBackupDamaged = errors.New("backup archive damaged")

type ProfileManifest struct {
	Format         int            `json:"format"`
	Created        string         `json:"created"`
	Generation     string         `json:"generation"`
	Schemas        map[string]int `json:"schemas"`
	Excluded       []string       `json:"excluded"`
	ClearedSecrets int            `json:"cleared_secrets"`
	Entries        []Entry        `json:"entries"`
}

func stagedEntries(stage string) ([]Entry, error) {
	var entries []Entry
	err := filepath.WalkDir(stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(stage, p)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		n, err := io.Copy(h, f)
		if err != nil {
			return err
		}
		entries = append(entries, Entry{Path: filepath.ToSlash(rel), Type: "file", Mode: 0600, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
		return nil
	})
	return entries, err
}

func writeArchive(folder, name, stage string, m ProfileManifest) (sum string, err error) {
	partial := filepath.Join(folder, "."+name+".partial")
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.Remove(partial)) }()
	h := sha256.New()
	err = errors.Join(f.Chmod(0600), writeMembers(io.MultiWriter(f, h), stage, m))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", err
	}
	written, err := CheckBackup(partial)
	if err == nil {
		err = Manifest{Entries: m.Entries}.check(Manifest{Entries: written.Entries})
	}
	if err != nil {
		return "", err
	}
	if err = os.Link(partial, filepath.Join(folder, name)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), SyncDir(folder)
}

func writeMembers(w io.Writer, stage string, m ProfileManifest) error {
	created, err := time.Parse(time.RFC3339, m.Created)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	member := func(name string, size int64, r io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0600, Size: size, ModTime: created}); err != nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	}
	data = append(data, '\n')
	if err = member(backupManifestName, int64(len(data)), bytes.NewReader(data)); err != nil {
		return err
	}
	for _, e := range m.Entries {
		src, err := os.Open(filepath.Join(stage, filepath.FromSlash(e.Path)))
		if err != nil {
			return err
		}
		err = errors.Join(member(e.Path, e.Size, io.LimitReader(src, e.Size)), src.Close())
		if err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), zw.Close())
}

func CheckBackup(path string) (m ProfileManifest, err error) {
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return m, fmt.Errorf("%w: %v", ErrBackupDamaged, err)
	}
	tr := tar.NewReader(zr)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != backupManifestName || hdr.Typeflag != tar.TypeReg || hdr.Size > maxManifestBytes {
		return m, fmt.Errorf("%w: manifest must come first", ErrBackupDamaged)
	}
	if err = json.NewDecoder(tr).Decode(&m); err != nil || m.Format != ProfileBackupFormat {
		return m, fmt.Errorf("%w: unreadable manifest", ErrBackupDamaged)
	}
	for _, e := range m.Entries {
		hdr, err := tr.Next()
		if err != nil || hdr.Name != e.Path || hdr.Typeflag != tar.TypeReg || hdr.Size != e.Size || !filepath.IsLocal(filepath.FromSlash(e.Path)) {
			return m, fmt.Errorf("%w: member %s", ErrBackupDamaged, e.Path)
		}
		h := sha256.New()
		if _, err = io.Copy(h, tr); err != nil || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
			return m, fmt.Errorf("%w: member %s", ErrBackupDamaged, e.Path)
		}
	}
	if _, err = tr.Next(); !errors.Is(err, io.EOF) {
		return m, fmt.Errorf("%w: members beyond the manifest", ErrBackupDamaged)
	}
	if _, err = io.Copy(io.Discard, zr); err != nil {
		return m, fmt.Errorf("%w: %v", ErrBackupDamaged, err)
	}
	return m, zr.Close()
}
