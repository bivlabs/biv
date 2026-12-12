package storagemigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/ext/extbind"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type RestoreItem struct {
	Kind           string `json:"kind"`
	Key            string `json:"key"`
	Outcome        string `json:"outcome"`
	OverFresh      bool   `json:"over_fresh,omitempty"`
	ClearedSecrets int    `json:"cleared_secrets,omitempty"`
}

type RestoreResult struct {
	State         string                    `json:"state"`
	Created       string                    `json:"backup_created"`
	Generation    string                    `json:"generation,omitempty"`
	Previous      string                    `json:"previous_generation,omitempty"`
	Counts        map[string]map[string]int `json:"counts"`
	Items         []RestoreItem             `json:"items"`
	RetypeSecrets int                       `json:"retype_secrets"`
	SignedIn      bool                      `json:"signed_in"`
}

const (
	RestoreDone    = "restored"
	RestoreNothing = "nothing_to_do"
)

type ProfileRestore struct {
	Dir, Archive                          string
	Schemas                               map[string]int
	afterStage, afterFiles, beforePublish func() error
	free                                  func(path string) (uint64, error)
}

func (r ProfileRestore) Check() (ProfileManifest, error) {
	m, _, err := r.check()
	return m, err
}

func (r ProfileRestore) check() (ProfileManifest, []byte, error) {
	m, raw, err := readRestoreManifest(r.Archive, r.Schemas)
	if err != nil {
		return m, nil, err
	}
	checked, err := CheckBackup(r.Archive)
	if err != nil {
		return m, nil, err
	}
	if !reflect.DeepEqual(checked.Entries, m.Entries) {
		return m, nil, fmt.Errorf("%w: archive changed while read", ErrBackupDamaged)
	}
	return m, raw, r.room(m)
}

func (r ProfileRestore) Run(ctx context.Context) (res RestoreResult, err error) {
	m, raw, err := r.check()
	if err != nil {
		return res, err
	}
	p, present, err := ReadPointer(r.Dir)
	if err != nil || !present {
		return res, errors.Join(err, errors.New("no active storage generation; start the runtime once"))
	}
	scratch, err := VerificationScratch(r.Dir)
	if err != nil {
		return res, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	from := filepath.Join(scratch, "backup")
	if err = os.Mkdir(from, 0700); err != nil {
		return res, err
	}
	if err = unpackBackup(r.Archive, raw, m, from); err != nil {
		return res, err
	}
	backup, err := openRestoreCopy(ctx, filepath.Join(from, backupStateName), r.Schemas)
	if err != nil {
		return res, err
	}
	defer func() { err = errors.Join(err, backup.Close()) }()
	root := filepath.Join(r.Dir, "storage")
	if err = clearRestoreStages(root); err != nil {
		return res, err
	}
	gen := NewGeneration()
	stage, final := filepath.Join(root, ".stage-"+gen), filepath.Join(root, gen)
	if err = os.Mkdir(stage, 0700); err != nil {
		return res, err
	}
	published := false
	defer func() {
		if !published {
			err = errors.Join(err, os.RemoveAll(stage), os.RemoveAll(final))
		}
	}()
	items, signedIn, err := restoreStage(ctx, backup, filepath.Join(root, p.Generation, backupStateName), filepath.Join(stage, backupStateName))
	if err != nil {
		return res, err
	}
	if err = restoreHook(r.afterStage); err != nil {
		return res, err
	}
	removed, err := removedRuns(r.Dir)
	if err != nil {
		return res, err
	}
	files, err := restoreFiles(r.Dir, from, m, removed)
	if err != nil {
		return res, err
	}
	if err = restoreHook(r.afterFiles); err != nil {
		return res, err
	}
	res = restoreReceipt(m, append(items, files...), signedIn)
	if !restoreChanged(items) {
		if !restoreChanged(files) {
			res.State = RestoreNothing
		}
		return res, nil
	}
	if err = errors.Join(os.Rename(stage, final), SyncDir(root)); err != nil {
		return res, err
	}
	if err = restoreHook(r.beforePublish); err != nil {
		return res, err
	}
	sum := sha256.Sum256(raw)
	published = true
	if err = publish(ctx, r.Dir, Pointer{Format: 1, Generation: gen, ManifestSHA256: hex.EncodeToString(sum[:])},
		func(ctx context.Context, _ string) error { return ctx.Err() }); err != nil {
		return res, err
	}
	res.Generation, res.Previous = gen, p.Generation
	return res, nil
}

func restoreHook(hook func() error) error {
	if hook == nil {
		return nil
	}
	return hook()
}

func restoreStage(ctx context.Context, backup *sqlite.DB, live, stagePath string) (items []RestoreItem, signedIn bool, err error) {
	for _, part := range []string{"", "-wal", "-journal"} {
		if err := copyRestoreFile(live+part, stagePath+part); err != nil && (part == "" || !errors.Is(err, os.ErrNotExist)) {
			return nil, false, err
		}
	}
	db, err := sqlite.Open(ctx, stagePath, sqlite.Options{})
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err = restoreStores(ctx, db); err != nil {
		return nil, false, err
	}
	if items, err = mergeRestoreTables(ctx, backup, db); err != nil {
		return nil, false, err
	}
	notes, err := mergeRestoreMemory(ctx, backup, db)
	if err != nil {
		return nil, false, err
	}
	if signedIn, err = restoreSignedIn(ctx, db); err != nil {
		return nil, false, err
	}
	return append(items, notes...), signedIn, errors.Join(Integrity(ctx, db), db.Checkpoint(ctx))
}

func openRestoreCopy(ctx context.Context, path string, schemas map[string]int) (db *sqlite.DB, err error) {
	if db, err = sqlite.Open(ctx, path, sqlite.Options{}); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, db.Close())
		}
	}()
	if err = restoreStores(ctx, db); err != nil {
		return db, err
	}
	return db, db.Read(ctx, func(tx *sql.Tx) error {
		for _, set := range restoreSets {
			var version sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT max(version) FROM "`+set+`"`).Scan(&version); err != nil {
				return err
			}
			if known := int64(schemas[set]); version.Int64 > known {
				return fmt.Errorf("%w: %s version %d", ErrBackupNewer, set, version.Int64)
			} else if version.Int64 != known {
				return fmt.Errorf("%s stayed at version %d after migrating", set, version.Int64)
			}
		}
		return nil
	})
}

var restoreSets = []string{"schema_migrations_memory", "schema_migrations_modelroster", "schema_migrations_skills",
	"schema_migrations_consent", "schema_migrations_ext_trust", "schema_migrations_ext_spend", "schema_migrations_ext_plugins"}

func restoreStores(ctx context.Context, db *sqlite.DB) error {
	open := []func() (any, error){
		func() (any, error) { return spend.Open(ctx, db, time.Now, time.Local) },
		func() (any, error) { return nil, extbind.MigratePluginSelection(ctx, db) },
		func() (any, error) { return memory.OpenSQL(ctx, db) },
		func() (any, error) { return modelroster.OpenSQL(ctx, db) },
		func() (any, error) { return skills.OpenSQL(ctx, db, "") },
		func() (any, error) { return consent.OpenSQL(ctx, db) },
		func() (any, error) { return trust.OpenSQL(ctx, db) },
	}
	for _, opener := range open {
		store, err := opener()
		if err != nil {
			return err
		}
		if c, ok := store.(io.Closer); ok {
			if err := c.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

func clearRestoreStages(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if name, ok := strings.CutPrefix(e.Name(), ".stage-"); ok && ValidGeneration(name) && e.IsDir() {
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func restoreReceipt(m ProfileManifest, items []RestoreItem, signedIn bool) RestoreResult {
	res := RestoreResult{State: RestoreDone, Created: m.Created, Counts: map[string]map[string]int{}, Items: []RestoreItem{}, SignedIn: signedIn}
	for _, item := range items {
		if res.Counts[item.Kind] == nil {
			res.Counts[item.Kind] = map[string]int{}
		}
		res.Counts[item.Kind][item.Outcome]++
		if item.Outcome != RestoreAlreadyHere {
			res.Items = append(res.Items, item)
		}
		res.RetypeSecrets += item.ClearedSecrets
	}
	return res
}

func restoreChanged(items []RestoreItem) bool {
	for _, item := range items {
		if item.Outcome == RestoreBroughtBack {
			return true
		}
	}
	return false
}
