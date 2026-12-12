package cli

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func backupActiveProfile(t *testing.T) (string, context.Context) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	storageOK(t, os.Chmod(dir, 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	path, err := resolveRuntimeStorage(ctx, dir)
	storageOK(t, errors.Join(err, release()))
	db, err := openActiveDB(ctx, path)
	storageOK(t, err)
	storageOK(t, errors.Join(db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO access_route VALUES ('openai-oauth','openai','oauth',1,'b1','r1','ready',NULL,NULL,0,0)`)
		return err
	}), db.Close()))
	return dir, ctx
}

func backupStateRows(t *testing.T, file, query string) int {
	t.Helper()
	f, err := os.Open(file)
	storageOK(t, err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	storageOK(t, err)
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		storageOK(t, err)
		if hdr.Name != "state.sqlite" {
			continue
		}
		dir := t.TempDir()
		storageOK(t, os.Chmod(dir, 0700))
		path := filepath.Join(dir, "state.sqlite")
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		storageOK(t, err)
		_, err = io.Copy(out, tr)
		storageOK(t, errors.Join(err, out.Close()))
		db, err := sqlite.OpenCheckpointed(t.Context(), path)
		storageOK(t, err)
		defer func() { storageOK(t, db.Close()) }()
		var n int
		storageOK(t, db.Read(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(query).Scan(&n) }))
		return n
	}
}

func TestStorageBackupBesideRunningEngine(t *testing.T) {
	dir, _ := backupActiveProfile(t)
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	defer func() { storageOK(t, release()) }()
	folder := filepath.Join(t.TempDir(), "backups")
	out, err := callStorage(t, dir, "backup", "--to", folder)
	storageOK(t, err)
	var res storagemigrate.BackupResult
	storageOK(t, json.Unmarshal([]byte(out), &res))
	p, present, err := storagemigrate.ReadPointer(dir)
	storageOK(t, err)
	raw, err := os.ReadFile(res.File)
	storageOK(t, err)
	sum := sha256.Sum256(raw)
	if !present || res.Generation != p.Generation || res.SHA256 != hex.EncodeToString(sum[:]) || filepath.Dir(res.File) != mustEval(t, folder) {
		t.Fatalf("result %+v", res)
	}
	m, err := storagemigrate.CheckBackup(res.File)
	storageOK(t, err)
	if len(m.Entries) != res.Entries || !reflect.DeepEqual(m.Schemas, activeSchemaVersions) {
		t.Fatalf("manifest %+v", m)
	}
	state := false
	for _, e := range m.Entries {
		state = state || e.Path == "state.sqlite"
		for _, never := range []string{"auth-control/", "credentials/", "control/", "storage"} {
			if strings.HasPrefix(e.Path, never) {
				t.Fatalf("archive holds %s", e.Path)
			}
		}
	}
	if !state || backupStateRows(t, res.File, `SELECT count(*) FROM access_route`) != 0 {
		t.Fatal("snapshot missing or holds account rows")
	}
}

func mustEval(t *testing.T, path string) string {
	t.Helper()
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	storageOK(t, err)
	return filepath.Join(parent, filepath.Base(path))
}

func TestStorageBackupRefusals(t *testing.T) {
	absent := func(t *testing.T, folder string) {
		t.Helper()
		if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("refused backup created its folder")
		}
	}
	t.Run("missing folder flag", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		if _, err := callStorage(t, dir, "backup"); !errors.Is(err, errUsage) {
			t.Fatalf("usage: %v", err)
		}
	})
	t.Run("no active generation", func(t *testing.T) {
		t.Setenv("TMPDIR", t.TempDir())
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir := t.TempDir()
		storageOK(t, os.Chmod(dir, 0700))
		folder := filepath.Join(t.TempDir(), "backups")
		if _, err := callStorage(t, dir, "backup", "--to", folder); err == nil {
			t.Fatal("backup without a generation")
		}
		absent(t, folder)
	})
	t.Run("busy preparation", func(t *testing.T) {
		dir, ctx := backupActiveProfile(t)
		lock, err := takePreparationLock(ctx, dir, true, false)
		storageOK(t, err)
		defer func() { storageOK(t, lock.Close()) }()
		folder := filepath.Join(t.TempDir(), "backups")
		if _, err := callStorage(t, dir, "backup", "--to", folder); err == nil {
			t.Fatal("backup during preparation")
		}
		absent(t, folder)
	})
}
