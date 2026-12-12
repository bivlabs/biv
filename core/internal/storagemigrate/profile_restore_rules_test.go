package storagemigrate

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestProfileRestoreRoundTripsEveryFile(t *testing.T) {
	restoreEnv(t)
	source := restoreProfile(t, restoreSource)
	archive := restoreArchive(t, source)
	dir := restoreProfile(t, restoreSide{})
	_, err := ProfileRestore{Dir: dir, Archive: archive, Schemas: restoreSchemas(t)}.Run(restoreCtx(t))
	storagecheck.OK(t, err)
	names, bodies := backupMembers(t, archive)
	files := 0
	for _, name := range names {
		if name == backupManifestName || name == backupStateName {
			continue
		}
		files++
		restored := filepath.Join(dir, filepath.FromSlash(name))
		got, err := os.ReadFile(restored)
		storagecheck.OK(t, err)
		was, err := os.Lstat(filepath.Join(source, filepath.FromSlash(name)))
		storagecheck.OK(t, err)
		now, err := os.Lstat(restored)
		storagecheck.OK(t, err)
		if !bytes.Equal(got, bodies[name]) || now.Mode() != was.Mode() {
			t.Fatalf("%s: mode %v, source %v, bytes equal %v", name, now.Mode(), was.Mode(), bytes.Equal(got, bodies[name]))
		}
	}
	registry, err := policy.Open(filepath.Join(dir, "policies"))
	storagecheck.OK(t, err)
	if _, err := registry.Get(restorePolicyDigest()); err != nil || files != len(restoreSource.files)+1 {
		t.Fatalf("policy: %v, files %d", err, files)
	}
}

func TestProfileRestoreLeavesStoresItDoesNotReadAlone(t *testing.T) {
	restoreEnv(t)
	ctx := restoreCtx(t)
	source := restoreProfile(t, restoreSide{language: "en"})
	p, _, err := ReadPointer(source)
	storagecheck.OK(t, err)
	db, err := sqlite.Open(ctx, filepath.Join(source, "storage", p.Generation, backupStateName), sqlite.Options{})
	storagecheck.OK(t, err)
	storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE schema_migrations_drafts(version INTEGER); INSERT INTO schema_migrations_drafts VALUES (1);
			CREATE TABLE schema_migrations_quota(version INTEGER); INSERT INTO schema_migrations_quota VALUES (9)`)
		return err
	}))
	schemas := restoreSchemas(t)
	schemas["schema_migrations_drafts"], schemas["schema_migrations_quota"] = 1, 9
	res, err := ProfileBackup{Dir: source, Folder: filepath.Join(t.TempDir(), "backups"), Generation: p.Generation, DB: db, Schemas: schemas}.Run(ctx)
	storagecheck.OK(t, errors.Join(err, db.Close()))
	known := restoreSchemas(t)
	known["schema_migrations_drafts"], known["schema_migrations_quota"] = 3, 1
	got, err := ProfileRestore{Dir: restoreProfile(t, restoreSide{}), Archive: res.File, Schemas: known}.Run(ctx)
	if err != nil || restoreOutcomes(got)["setting user_language"] != RestoreBroughtBack {
		t.Fatalf("restore with stores it does not read: %+v %v", got, err)
	}
}

func TestProfileRestoreReadsTheRemovalRecordStrictly(t *testing.T) {
	restoreEnv(t)
	archive := restoreArchive(t, restoreProfile(t, restoreSource))
	schemas := restoreSchemas(t)
	record := filepath.Join("removed", "conversations.jsonl")
	t.Run("a damaged line", func(t *testing.T) {
		dir := restoreProfile(t, restoreTarget)
		line, err := os.ReadFile(filepath.Join(dir, record))
		storagecheck.OK(t, err)
		storagecheck.OK(t, os.WriteFile(filepath.Join(dir, record), append([]byte("{not a record\n"), line...), 0600))
		before := restoreTree(t, dir)
		if _, err := (ProfileRestore{Dir: dir, Archive: archive, Schemas: schemas}).Run(restoreCtx(t)); err == nil {
			t.Fatal("a damaged removal record was read")
		}
		if after := restoreTree(t, dir); !reflect.DeepEqual(after, before) {
			t.Fatal("a refused restore changed the profile")
		}
	})
	t.Run("an unfinished last line", func(t *testing.T) {
		dir := restoreProfile(t, restoreTarget)
		line, err := os.ReadFile(filepath.Join(dir, record))
		storagecheck.OK(t, err)
		storagecheck.OK(t, os.WriteFile(filepath.Join(dir, record), append(line, []byte(`{"v":1,"id":"half`)...), 0600))
		res, err := ProfileRestore{Dir: dir, Archive: archive, Schemas: schemas}.Run(restoreCtx(t))
		if err != nil || restoreOutcomes(res)["conversation runs/r2.jsonl"] != RestoreKeptRemoved {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

func TestProfileRestoreRefusesWithoutRoom(t *testing.T) {
	tmp := restoreEnv(t)
	archive := restoreArchive(t, restoreProfile(t, restoreSource))
	dir := restoreProfile(t, restoreTarget)
	before := restoreTree(t, dir)
	asked := []string{}
	job := ProfileRestore{Dir: dir, Archive: archive, Schemas: restoreSchemas(t),
		free: func(path string) (uint64, error) { asked = append(asked, path); return 1, nil }}
	if _, err := job.Check(); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("check: %v", err)
	}
	if _, err := job.Run(restoreCtx(t)); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("run: %v", err)
	}
	if after := restoreTree(t, dir); !reflect.DeepEqual(after, before) || len(asked) == 0 || !strings.HasPrefix(asked[0], "/") {
		t.Fatalf("changed or never asked: %v", asked)
	}
	restoreScratchLeft(t, tmp)
}
