package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
)

func restoreCmdArchive(t *testing.T) string {
	t.Helper()
	dir, ctx := backupActiveProfile(t)
	db, err := openActiveDB(ctx, restoreCmdState(t, dir))
	storageOK(t, err)
	_, err = modelroster.OpenSQL(ctx, db)
	storageOK(t, err)
	storageOK(t, errors.Join(db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO user_language VALUES (1, 'en')`)
		return err
	}), db.Close()))
	out, err := restoreCmdCall(t, dir, "backup", "--to", filepath.Join(t.TempDir(), "backups"))
	storageOK(t, err)
	var res storagemigrate.BackupResult
	storageOK(t, json.Unmarshal([]byte(out), &res))
	return res.File
}

func restoreCmdState(t *testing.T, dir string) string {
	t.Helper()
	p, _, err := storagemigrate.ReadPointer(dir)
	storageOK(t, err)
	return filepath.Join(dir, "storage", p.Generation, "state.sqlite")
}

func restoreCmdCall(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), append([]string{"--data-dir", dir, "storage"}, args...), Streams{Out: &out, Err: &bytes.Buffer{}})
	return out.String(), err
}

func restoreCmdReceipt(t *testing.T, out string) restoreReceipt {
	t.Helper()
	var r restoreReceipt
	storageOK(t, json.Unmarshal([]byte(out), &r))
	return r
}

func restoreCmdTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	storageOK(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".lock") {
			return err
		}
		body, err := os.ReadFile(p)
		sum := sha256.Sum256(body)
		out[p] = hex.EncodeToString(sum[:])
		return err
	}))
	return out
}

func restoreCmdLanguage(t *testing.T, dir string) (language, routes string) {
	t.Helper()
	db, err := openActiveDB(t.Context(), restoreCmdState(t, dir))
	storageOK(t, err)
	defer func() { storageOK(t, db.Close()) }()
	storageOK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT group_concat(route || '=' || configured || '/' || revision) FROM access_route`).Scan(&routes); err != nil {
			return err
		}
		var present bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = 'user_language')`).Scan(&present); err != nil || !present {
			return err
		}
		return tx.QueryRow(`SELECT coalesce((SELECT language FROM user_language), '')`).Scan(&language)
	}))
	return language, routes
}

func TestStorageRestoreOnAStoppedProfile(t *testing.T) {
	archive := restoreCmdArchive(t)
	dir, _ := backupActiveProfile(t)
	_, signIns := restoreCmdLanguage(t, dir)
	out, err := restoreCmdCall(t, dir, "restore", "--from", archive)
	storageOK(t, err)
	r := restoreCmdReceipt(t, out)
	if r.State != storagemigrate.RestoreDone || r.Restart != "" || !r.SignedIn || r.Counts["setting"][storagemigrate.RestoreBroughtBack] != 1 {
		t.Fatalf("receipt %+v", r)
	}
	if language, routes := restoreCmdLanguage(t, dir); language != "en" || routes != signIns {
		t.Fatalf("after restore %q %q, sign-ins before %q", language, routes, signIns)
	}
	before := restoreCmdTree(t, dir)
	out, err = restoreCmdCall(t, dir, "restore", "--from", archive)
	storageOK(t, err)
	if r := restoreCmdReceipt(t, out); r.State != storagemigrate.RestoreNothing || r.Generation != "" {
		t.Fatalf("second run %+v", r)
	}
	if after := restoreCmdTree(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatal("the second run changed the profile")
	}
	if _, err := restoreCmdCall(t, dir, "restore"); !errors.Is(err, errUsage) {
		t.Fatalf("usage: %v", err)
	}
}

func TestStorageRestoreRefusesADamagedArchive(t *testing.T) {
	archive := restoreCmdArchive(t)
	raw, err := os.ReadFile(archive)
	storageOK(t, err)
	raw[len(raw)-12] ^= 0xff
	damaged := filepath.Join(t.TempDir(), "damaged.tar.gz")
	storageOK(t, os.WriteFile(damaged, raw, 0600))
	dir, _ := backupActiveProfile(t)
	before := restoreCmdTree(t, dir)
	out, err := restoreCmdCall(t, dir, "restore", "--from", damaged)
	if !errors.Is(err, errRestoreRefused) {
		t.Fatalf("refusal: %v", err)
	}
	if r := restoreCmdReceipt(t, out); r.State != "refused" || r.Reason != "damaged" {
		t.Fatalf("receipt %+v", r)
	}
	if after := restoreCmdTree(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatal("a refused archive changed the profile")
	}
}

type restoreCmdEngine struct {
	active        int
	stops, starts int
	startErr      error
	stopErr       error
	onStop        func()
	checkOnly     bool
	check         func(storagemigrate.ProfileRestore) (storagemigrate.ProfileManifest, error)
}

func (e *restoreCmdEngine) run(t *testing.T, dir, archive string) (restoreReceipt, error) {
	t.Helper()
	var out bytes.Buffer
	r := newRestoreRun(storageCommand{command: command{directory: dir, io: Streams{Out: &out, Err: &bytes.Buffer{}}}}, archive)
	if e.check != nil {
		r.check = e.check
	}
	r.running = func(context.Context) bool { return true }
	r.busy = func(context.Context) (int, error) { return e.active, nil }
	r.stop = func(context.Context) error {
		e.stops++
		if e.onStop != nil {
			e.onStop()
		}
		return e.stopErr
	}
	r.start = func(context.Context) error {
		e.starts++
		return e.startErr
	}
	err := storageRestore(t.Context(), r, e.checkOnly)
	return restoreCmdReceipt(t, out.String()), err
}

func TestStorageRestoreWithARunningEngine(t *testing.T) {
	archive := restoreCmdArchive(t)
	t.Run("work in progress", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		before := restoreCmdTree(t, dir)
		e := &restoreCmdEngine{active: 2}
		r, err := e.run(t, dir, archive)
		if !errors.Is(err, errRestoreRefused) || r.Reason != "busy" || r.ActiveWork != 2 || e.stops != 0 || e.starts != 0 {
			t.Fatalf("receipt %+v err %v engine %+v", r, err, e)
		}
		if after := restoreCmdTree(t, dir); !reflect.DeepEqual(after, before) {
			t.Fatal("a busy refusal changed the profile")
		}
	})
	t.Run("idle", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		e := &restoreCmdEngine{}
		r, err := e.run(t, dir, archive)
		storageOK(t, err)
		if r.State != storagemigrate.RestoreDone || r.Restart != "started" || e.stops != 1 || e.starts != 1 {
			t.Fatalf("receipt %+v engine %+v", r, e)
		}
	})
	t.Run("does not start again", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		e := &restoreCmdEngine{startErr: errors.New("no start")}
		r, err := e.run(t, dir, archive)
		storageOK(t, err)
		if language, _ := restoreCmdLanguage(t, dir); r.State != storagemigrate.RestoreDone || r.Restart != "failed" || e.starts != 1 || language != "en" {
			t.Fatalf("receipt %+v engine %+v", r, e)
		}
	})
	t.Run("a stop that fails", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		e := &restoreCmdEngine{stopErr: errors.New("no stop")}
		r, err := e.run(t, dir, archive)
		if err == nil || r.State != "failed" || r.Restart != "started" || e.stops != 1 || e.starts != 1 {
			t.Fatalf("receipt %+v err %v engine %+v", r, err, e)
		}
	})
	t.Run("no room", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		before := restoreCmdTree(t, dir)
		e := &restoreCmdEngine{check: func(storagemigrate.ProfileRestore) (storagemigrate.ProfileManifest, error) {
			return storagemigrate.ProfileManifest{}, storagemigrate.ErrNoRoom
		}}
		r, err := e.run(t, dir, archive)
		if !errors.Is(err, errRestoreRefused) || r.Reason != "no_room" || e.stops != 0 || e.starts != 0 {
			t.Fatalf("receipt %+v err %v engine %+v", r, err, e)
		}
		if after := restoreCmdTree(t, dir); !reflect.DeepEqual(after, before) {
			t.Fatal("a refusal for room changed the profile")
		}
	})
	t.Run("fails after the stop", func(t *testing.T) {
		dir, _ := backupActiveProfile(t)
		moved := filepath.Join(t.TempDir(), "copy.tar.gz")
		raw, err := os.ReadFile(archive)
		storageOK(t, err)
		storageOK(t, os.WriteFile(moved, raw, 0600))
		e := &restoreCmdEngine{onStop: func() { storageOK(t, os.Remove(moved)) }}
		r, err := e.run(t, dir, moved)
		if language, _ := restoreCmdLanguage(t, dir); err == nil || r.State != "failed" || r.Restart != "started" || e.starts != 1 || language != "" {
			t.Fatalf("receipt %+v err %v engine %+v", r, err, e)
		}
	})
}

func TestStorageRestoreCheckChangesNothing(t *testing.T) {
	archive := restoreCmdArchive(t)
	dir, _ := backupActiveProfile(t)
	before := restoreCmdTree(t, dir)
	lock := filepath.Join(dir, "prepare.lock")
	_, lockBefore := os.Stat(lock)
	out, err := restoreCmdCall(t, dir, "restore", "--from", archive, "--check")
	storageOK(t, err)
	r := restoreCmdReceipt(t, out)
	if r.State != "ready" || r.Running || r.Created == "" || r.Generation != "" {
		t.Fatalf("check %+v", r)
	}
	if after := restoreCmdTree(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatal("a check changed the profile")
	}
	if _, lockAfter := os.Stat(lock); (lockBefore == nil) != (lockAfter == nil) {
		t.Fatal("a check created the preparation lock")
	}
	e := &restoreCmdEngine{active: 1, checkOnly: true}
	if r, err := e.run(t, dir, archive); !errors.Is(err, errRestoreRefused) || r.Reason != "busy" || !r.Running || e.stops != 0 {
		t.Fatalf("busy check %+v %v %+v", r, err, e)
	}
	e = &restoreCmdEngine{checkOnly: true}
	if r, err := e.run(t, dir, archive); err != nil || r.State != "ready" || !r.Running || e.stops != 0 || e.starts != 0 {
		t.Fatalf("idle check %+v %v %+v", r, err, e)
	}
}
