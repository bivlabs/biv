package cli

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func storageBootError(err error) error {
	return fmt.Errorf("profile storage: %w; run `biv-core storage status`", err)
}

func activeStatePath(dir string) (string, error) {
	p, present, err := storagemigrate.ReadPointer(dir)
	if err != nil {
		return "", storageBootError(fmt.Errorf("storage-format: %w", err))
	}
	if present {
		return filepath.Join(dir, "storage", p.Generation, "state.sqlite"), nil
	}
	l, err := storageLayout(dir, "")
	if err != nil {
		return "", storageBootError(err)
	}
	if len(l.Inactive) != 0 {
		return "", storageBootError(fmt.Errorf("storage-format missing for generation %s", l.Inactive[0]))
	}
	return "", nil
}

func resolveRuntimeStorage(ctx context.Context, dir string) (string, error) {
	path, err := activeStatePath(dir)
	if err != nil || path != "" {
		return path, err
	}
	r, err := storagemigrate.Plan(dir)
	for _, src := range r.Sources {
		if !src.Missing || len(r.Blocking) != 0 {
			return "", errors.New("legacy storage found; stop and run `biv-core storage migrate --dry-run`, then `biv-core storage migrate --backup-dir <dir>`")
		}
	}
	if err != nil {
		return "", storageBootError(err)
	}
	if err := access.CreateEnvelope(ctx, access.Config{Directory: filepath.Join(dir, access.ProfileDirectory), Vault: credentials.New(filepath.Join(dir, "credentials"))}); err != nil {
		return "", storageBootError(err)
	}
	r, err = storagemigrate.Plan(dir)
	if err != nil {
		return "", storageBootError(err)
	}
	for _, src := range r.Sources {
		if src.Name != "access" && !src.Missing {
			return "", storageBootError(errors.New("legacy storage appeared during initialization"))
		}
	}
	m, err := storagemigrate.Inventory(dir, r)
	if err != nil {
		return "", storageBootError(err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	p := storagemigrate.Pointer{Format: 1, Generation: storagemigrate.NewGeneration(), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(append(data, '\n')))}
	if err := storagemigrate.Install(ctx, dir, p, m, func(ctx context.Context, _ string) error { return ctx.Err() }); err != nil {
		return "", storageBootError(err)
	}
	return activeStatePath(dir)
}

func openActiveDB(ctx context.Context, path string) (*sqlite.DB, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() < 100 {
		return nil, errors.New("state.sqlite: truncated database header")
	}
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		return nil, err
	}
	if err := storagemigrate.Integrity(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := checkActiveVersions(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

var activeSchemaVersions = map[string]int{
	"schema_migrations_memory": 2, "schema_migrations_modelroster": 8, "schema_migrations_quota": 1,
	"schema_migrations_drafts": 1, "schema_migrations_skills": 2, "schema_migrations_claudecode": 1,
	"schema_migrations_access": 1, "schema_migrations_authflow": 1,
	"schema_migrations_ext_trust": 1, "schema_migrations_ext_offers": 1, "schema_migrations_ext_plugins": 1,
	"schema_migrations_ext_spend": 1, "schema_migrations_consent": 1, "schema_migrations_uploads": 1,
}

func checkActiveVersions(ctx context.Context, db *sqlite.DB) error {
	known := activeSchemaVersions
	return db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE name GLOB 'schema_migrations*'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			max, ok := known[name]
			if !ok {
				return fmt.Errorf("unknown migration set %s", name)
			}
			var version int
			if err := tx.QueryRowContext(ctx, "SELECT max(version) FROM "+name).Scan(&version); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if version > max {
				return fmt.Errorf("newer schema in %s: version %d, last known %d", name, version, max)
			}
		}
		return rows.Err()
	})
}

func (s storageCommand) verify(ctx context.Context) (err error) {
	p, present, err := storagemigrate.ReadPointer(s.directory)
	if err != nil {
		return fmt.Errorf("storage-format: %w", err)
	}
	if !present {
		return errors.New("no active storage generation")
	}
	path := filepath.Join(s.directory, "storage", p.Generation, "state.sqlite")
	tmp, err := storagemigrate.VerificationScratch(s.directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	copyPath := filepath.Join(tmp, "state.sqlite")
	for _, part := range []string{"", "-wal", "-journal"} {
		err := copyIndexFile(path+part, copyPath+part)
		if part != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
	}
	db, err := openActiveDB(ctx, copyPath)
	if err != nil {
		return fmt.Errorf("verify state.sqlite: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	plan, err := storagemigrate.Plan(s.directory)
	if err != nil && len(plan.Blocking) == 0 {
		return errors.New("could not inspect profile sources")
	}
	var diff storagemigrate.Diff
	for _, problem := range plan.Blocking {
		if problem.Source == "access" {
			return errors.New("invalid or unreadable access signing envelope")
		}
		diff.Changes = append(diff.Changes, storagemigrate.Change{Source: problem.Source,
			Difference: legacyio.Difference{Path: "$", Detail: "invalid or unreadable legacy source"}})
	}
	hasLegacy := false
	for _, src := range plan.Sources {
		if src.Name == "access" {
			if src.Missing {
				return errors.New("missing access signing envelope")
			}
		} else if !src.Missing {
			hasLegacy = true
		}
	}
	result := map[string]any{"generation": p.Generation, "integrity": "ok"}
	if hasLegacy && len(diff.Changes) == 0 {
		diff, err = storagemigrate.Compare(ctx, s.directory, db)
		if err != nil {
			if len(diff.Changes) != 0 {
				result["diff"] = diff.Changes
				return errors.Join(errors.New("SQL store unreadable during legacy comparison"), s.print(result))
			}
			return errors.New("legacy comparison failed")
		}
	}
	switch {
	case len(diff.Changes) != 0:
		result["legacy"] = "differs"
		result["count"] = len(diff.Changes)
		result["diff"] = diff.Changes
	case hasLegacy:
		result["legacy"] = "matches"
		result["result"] = "legacy unchanged since migration"
	default:
		result["legacy"] = "none"
	}
	return s.print(result)
}
