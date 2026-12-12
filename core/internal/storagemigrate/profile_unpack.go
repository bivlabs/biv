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
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/policy"
)

const (
	maxRestoreEntries = 1 << 20
	maxRestoreBytes   = 64 << 30
)

var ErrBackupNewer = errors.New("backup made by a newer Biv Core")

func restoreMember(p string) bool {
	if p == "" || path.Clean(p) != p || !filepath.IsLocal(filepath.FromSlash(p)) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	if p == backupStateName || slices.Contains(journalFiles, p) || slices.Contains(backupConfigs, p) {
		return true
	}
	return slices.ContainsFunc(backupTrees, func(tree string) bool { return strings.HasPrefix(p, tree+"/") })
}

func restorePolicyName(e Entry) bool {
	name, ok := strings.CutPrefix(e.Path, "policies/")
	return !ok || name == e.SHA256 && (policy.Selection{SHA256: name}).Validate() == nil
}

func readRestoreManifest(file string, schemas map[string]int) (m ProfileManifest, raw []byte, err error) {
	f, err := os.Open(file)
	if err != nil {
		return m, nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return m, nil, fmt.Errorf("%w: %v", ErrBackupDamaged, err)
	}
	hdr, err := tar.NewReader(zr).Next()
	if err != nil || hdr.Name != backupManifestName || hdr.Typeflag != tar.TypeReg || hdr.Size > maxManifestBytes {
		return m, nil, fmt.Errorf("%w: manifest must come first", ErrBackupDamaged)
	}
	if raw, err = io.ReadAll(io.LimitReader(zr, hdr.Size)); err != nil || int64(len(raw)) != hdr.Size {
		return m, nil, fmt.Errorf("%w: unreadable manifest", ErrBackupDamaged)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&m); err != nil || m.Format != ProfileBackupFormat {
		return m, nil, fmt.Errorf("%w: unreadable manifest", ErrBackupDamaged)
	}
	if _, err = time.Parse(time.RFC3339, m.Created); err != nil || len(m.Entries) > maxRestoreEntries {
		return m, nil, fmt.Errorf("%w: manifest header", ErrBackupDamaged)
	}
	var total int64
	seen := make(map[string]bool, len(m.Entries))
	for _, e := range m.Entries {
		if !restoreMember(e.Path) || seen[e.Path] || e.Type != "file" || e.Size < 0 || len(e.SHA256) != 64 || !restorePolicyName(e) {
			return m, nil, fmt.Errorf("%w: member %s", ErrBackupDamaged, e.Path)
		}
		seen[e.Path] = true
		if total += e.Size; total > maxRestoreBytes {
			return m, nil, fmt.Errorf("%w: archive larger than a restore reads", ErrBackupDamaged)
		}
	}
	if !seen[backupStateName] {
		return m, nil, fmt.Errorf("%w: no database", ErrBackupDamaged)
	}
	for _, set := range restoreSets {
		if version, known := m.Schemas[set], schemas[set]; version > known {
			return m, nil, fmt.Errorf("%w: %s version %d", ErrBackupNewer, set, version)
		}
	}
	return m, raw, nil
}

func unpackBackup(file string, raw []byte, m ProfileManifest, dest string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBackupDamaged, err)
	}
	tr := tar.NewReader(zr)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != backupManifestName || hdr.Typeflag != tar.TypeReg || hdr.Size != int64(len(raw)) {
		return fmt.Errorf("%w: manifest changed", ErrBackupDamaged)
	}
	if again, err := io.ReadAll(io.LimitReader(tr, hdr.Size)); err != nil || !bytes.Equal(again, raw) {
		return fmt.Errorf("%w: manifest changed", ErrBackupDamaged)
	}
	for _, e := range m.Entries {
		hdr, err := tr.Next()
		if err != nil || hdr.Name != e.Path || hdr.Typeflag != tar.TypeReg || hdr.Size != e.Size {
			return fmt.Errorf("%w: member %s", ErrBackupDamaged, e.Path)
		}
		if err := unpackMember(tr, e, filepath.Join(dest, filepath.FromSlash(e.Path))); err != nil {
			return err
		}
	}
	if _, err = tr.Next(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: members beyond the manifest", ErrBackupDamaged)
	}
	if _, err = io.Copy(io.Discard, zr); err != nil {
		return fmt.Errorf("%w: %v", ErrBackupDamaged, err)
	}
	return zr.Close()
}

func unpackMember(r io.Reader, e Entry, dest string) (err error) {
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(r, e.Size))
	if err != nil {
		return err
	}
	if n != e.Size || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		return fmt.Errorf("%w: member %s", ErrBackupDamaged, e.Path)
	}
	return nil
}
