package storagemigrate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type Pointer struct {
	Format         int    `json:"format"`
	Generation     string `json:"generation"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

var generationPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[a-f0-9]{16}$`)

func NewGeneration() string {
	var b [8]byte
	rand.Read(b[:])
	return time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b[:])
}

func ValidGeneration(name string) bool { return generationPattern.MatchString(name) }

func ReadPointer(dir string) (Pointer, bool, error) {
	var p Pointer
	root, err := legacyio.OpenDir(dir, nil)
	if err != nil {
		return p, false, err
	}
	defer root.Close()
	private := func(st os.FileInfo) error {
		if st.Mode() != 0600 {
			return fmt.Errorf("storage-format must be a private regular file")
		}
		return nil
	}
	b, err := legacyio.ReadAt(root, "storage-format", &legacyio.Report{}, 4096, private)
	if errors.Is(err, os.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, true, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return p, true, err
	}
	if err = p.validate(); err != nil {
		return p, true, err
	}
	storage, err := legacyio.At(root, "storage").Directory(nil)
	if err != nil {
		return p, true, err
	}
	defer storage.Close()
	gen, err := legacyio.At(storage, p.Generation).Directory(nil)
	if err != nil {
		return p, true, err
	}
	defer gen.Close()
	return p, true, sqlite.CheckPrivateFiles(filepath.Join(gen.Name(), "state.sqlite"))
}

func (p Pointer) validate() error {
	if p.Format != 1 {
		return fmt.Errorf("unsupported storage format %d", p.Format)
	}
	if !ValidGeneration(p.Generation) {
		return errors.New("invalid storage generation")
	}
	if b, e := hex.DecodeString(p.ManifestSHA256); e != nil || len(b) != 32 {
		return errors.New("invalid manifest SHA-256")
	}
	return nil
}

func SyncDir(path string) error {
	f, err := legacyio.OpenDir(path, nil)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
