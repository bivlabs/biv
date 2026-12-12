package storagemigrate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type BackupResult struct {
	File           string `json:"file"`
	SHA256         string `json:"sha256"`
	Entries        int    `json:"entries"`
	Bytes          int64  `json:"bytes"`
	Generation     string `json:"generation"`
	ClearedSecrets int    `json:"cleared_secrets"`
}

type ProfileBackup struct {
	Dir, Folder   string
	Generation    string
	DB            *sqlite.DB
	Schemas       map[string]int
	afterSnapshot func()
}

var backupExcluded = []string{"sign-ins", "keys", "logs", "caches", "sockets", "locks", "installed-add-ons", "legacy-sources"}

var signInTables = []string{"access_receipt", "access_request", "access_route", "authflow_event", "authflow_login"}

func (b ProfileBackup) Run(ctx context.Context) (r BackupResult, err error) {
	if !ValidGeneration(b.Generation) || b.DB == nil {
		return r, errors.New("active generation and its database required")
	}
	folder, err := backupFolder(b.Dir, b.Folder)
	if err != nil {
		return r, err
	}
	scratch, err := VerificationScratch(b.Dir)
	if err != nil {
		return r, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(scratch)) }()
	stage := filepath.Join(scratch, "stage")
	if err = os.Mkdir(stage, 0700); err != nil {
		return r, err
	}
	created := time.Now().UTC().Truncate(time.Second)
	if err = snapshotState(ctx, b.DB, scratch, filepath.Join(stage, backupStateName)); err != nil {
		return r, err
	}
	if b.afterSnapshot != nil {
		b.afterSnapshot()
	}
	cleared, err := copyProfileFiles(b.Dir, stage)
	if err != nil {
		return r, err
	}
	entries, err := stagedEntries(stage)
	if err != nil {
		return r, err
	}
	m := ProfileManifest{Format: ProfileBackupFormat, Created: created.Format(time.RFC3339), Generation: b.Generation,
		Schemas: b.Schemas, Excluded: backupExcluded, ClearedSecrets: cleared, Entries: entries}
	name := "biv-backup-" + NewGeneration() + ".tar.gz"
	sum, err := writeArchive(folder, name, stage, m)
	if err != nil {
		return r, err
	}
	return BackupResult{File: filepath.Join(folder, name), SHA256: sum, Entries: len(entries),
		Bytes: Manifest{Entries: entries}.Bytes(), Generation: b.Generation, ClearedSecrets: cleared}, nil
}

func backupFolder(dir, folder string) (string, error) {
	p, err := outside(dir, folder)
	if err != nil {
		return "", err
	}
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.Mkdir(p, 0700); err != nil {
			return "", err
		}
		if err = errors.Join(os.Chmod(p, 0700), SyncDir(filepath.Dir(p))); err != nil {
			return "", err
		}
		st, err = os.Lstat(p)
	}
	if err != nil {
		return "", err
	}
	if st.Mode() != os.ModeDir|0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errors.New("backup folder must be a directory owned by the current user with mode 0700")
	}
	return p, nil
}

func snapshotState(ctx context.Context, live *sqlite.DB, work, dest string) (err error) {
	path := filepath.Join(work, backupStateName)
	if err = live.SnapshotInto(ctx, path); err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	db, err := sqlite.Open(ctx, path, sqlite.Options{Readers: 1})
	if err != nil {
		return err
	}
	err = db.Write(ctx, func(tx *sql.Tx) error { return clearSignIns(ctx, tx) })
	if err == nil {
		err = db.Checkpoint(ctx)
	}
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	closed, err := sqlite.OpenCheckpointed(ctx, path)
	if err != nil {
		return err
	}
	if err = errors.Join(Integrity(ctx, closed), closed.Close()); err != nil {
		return err
	}
	return os.Rename(path, dest)
}

func clearSignIns(ctx context.Context, tx *sql.Tx) error {
	for _, table := range signInTables {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	return nil
}
