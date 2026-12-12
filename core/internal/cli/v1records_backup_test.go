package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
)

const (
	v1RecordsBackup       = "../testdata/v1records/backup"
	v1RecordsBackupGolden = "../testdata/v1records/backup.golden.json"
)

type v1RecordsArchive struct {
	Manifest storagemigrate.ProfileManifest `json:"manifest"`
	Restored map[string]int                 `json:"restored"`
}

func TestV1RecordsBackupRereads(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteBackup(t)
	}
	archives, err := filepath.Glob(filepath.Join(v1RecordsBackup, "biv-backup-*.tar.gz"))
	storageOK(t, err)
	if len(archives) != 1 {
		t.Fatalf("want one version-1 backup, have %d", len(archives))
	}
	first := v1RecordsReadArchive(t, archives[0])
	got, err := json.MarshalIndent(first, "", "  ")
	storageOK(t, err)
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		storageOK(t, os.WriteFile(v1RecordsBackupGolden, got, 0644))
	}
	want, err := os.ReadFile(v1RecordsBackupGolden)
	storageOK(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 backup reads differently from %s at byte %d", v1RecordsBackupGolden, v1RecordsFirstDiff(got, want))
	}
	again := v1RecordsReadArchive(t, v1RecordsBackupOf(t, first.dir))
	if a, b := v1RecordsArchiveShape(first), v1RecordsArchiveShape(again); !reflect.DeepEqual(a, b) {
		t.Fatalf("the re-encoded backup reads differently:\n%+v\n%+v", a, b)
	}
}

type v1RecordsArchiveRead struct {
	v1RecordsArchive
	dir string
}

func v1RecordsReadArchive(t *testing.T, path string) v1RecordsArchiveRead {
	t.Helper()
	data, err := os.ReadFile(path)
	storageOK(t, err)
	private := filepath.Join(t.TempDir(), filepath.Base(path))
	storageOK(t, os.WriteFile(private, data, 0600))
	m, err := storagemigrate.CheckBackup(private)
	storageOK(t, err)
	dir := filepath.Join(t.TempDir(), "fresh")
	storageOK(t, os.Mkdir(dir, 0700))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	func() {
		release, err := server.LockInstance(dir)
		storageOK(t, err)
		defer func() { storageOK(t, release()) }()
		_, err = resolveRuntimeStorage(ctx, dir)
		storageOK(t, err)
	}()
	res, err := storagemigrate.ProfileRestore{Dir: dir, Archive: private, Schemas: activeSchemaVersions}.Run(ctx)
	storageOK(t, err)
	restored := map[string]int{}
	for _, item := range res.Items {
		restored[item.Kind+":"+item.Outcome]++
	}
	return v1RecordsArchiveRead{v1RecordsArchive{Manifest: m, Restored: restored}, dir}
}

func v1RecordsBackupOf(t *testing.T, dir string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	defer func() { storageOK(t, release()) }()
	p, present, err := storagemigrate.ReadPointer(dir)
	storageOK(t, err)
	if !present {
		t.Fatal("the profile has no active generation")
	}
	db, err := openActiveDB(ctx, filepath.Join(dir, "storage", p.Generation, "state.sqlite"))
	storageOK(t, err)
	defer func() { storageOK(t, db.Close()) }()
	result, err := storagemigrate.ProfileBackup{Dir: dir, Folder: filepath.Join(t.TempDir(), "backups"), Generation: p.Generation,
		DB: db, Schemas: activeSchemaVersions}.Run(ctx)
	storageOK(t, err)
	return result.File
}

type v1RecordsShape struct {
	Format   int
	Schemas  map[string]int
	Excluded []string
	Members  []string
	Restored map[string]int
}

func v1RecordsArchiveShape(a v1RecordsArchiveRead) v1RecordsShape {
	s := v1RecordsShape{Format: a.Manifest.Format, Schemas: a.Manifest.Schemas, Excluded: a.Manifest.Excluded, Restored: map[string]int{}}
	for item, n := range a.Restored {
		if strings.HasSuffix(item, ":"+storagemigrate.RestoreBroughtBack) {
			s.Restored[item] = n
		}
	}
	for _, e := range a.Manifest.Entries {
		s.Members = append(s.Members, e.Path)
	}
	slices.Sort(s.Members)
	return s
}

func v1RecordsWriteBackup(t *testing.T) {
	t.Helper()
	archive := v1RecordsBackupOf(t, v1RecordsInstall(t, v1RecordsProfile))
	storageOK(t, os.RemoveAll(v1RecordsBackup))
	storageOK(t, v1RecordsCopy(archive, filepath.Join(v1RecordsBackup, filepath.Base(archive))))
}
