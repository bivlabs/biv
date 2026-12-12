package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
)

var (
	migrationName = regexp.MustCompile(`^([0-9]{4})_(.+)\.sql$`)
	setName       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
)

type migration struct {
	name string
	sql  []byte
	hash [sha256.Size]byte
}

func Migrate(ctx context.Context, db *DB, fsys fs.FS) error {
	return migrate(ctx, db, "schema_migrations", fsys)
}

func MigrateSet(ctx context.Context, db *DB, set string, fsys fs.FS) error {
	if !setName.MatchString(set) {
		return fmt.Errorf("invalid migration set %q", set)
	}
	return migrate(ctx, db, "schema_migrations_"+set, fsys)
}

func migrate(ctx context.Context, db *DB, table string, fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return err
	}
	var migrations []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return fmt.Errorf("invalid migration name %q: want NNNN_name.sql", e.Name())
		}
		version, _ := strconv.Atoi(m[1])
		if want := len(migrations) + 1; version != want {
			return fmt.Errorf("migration numbering gap or duplicate: expected %04d, found %s", want, e.Name())
		}
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return err
		}
		migrations = append(migrations, migration{e.Name(), body, sha256.Sum256(body)})
	}

	conn, err := db.writer.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var applied int
	err = transact(ctx, conn, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (
			version INTEGER PRIMARY KEY, sha256 BLOB NOT NULL, applied_at TEXT NOT NULL
		) STRICT`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT version, sha256 FROM "+table+" ORDER BY version")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var version int
			var hash []byte
			if err := rows.Scan(&version, &hash); err != nil {
				return err
			}
			switch {
			case version > len(migrations):
				return fmt.Errorf("newer schema: recorded version %04d, last available %04d", version, len(migrations))
			case version != applied+1:
				return fmt.Errorf("migration history gap: expected %04d, found %04d", applied+1, version)
			case !bytes.Equal(hash, migrations[applied].hash[:]):
				return fmt.Errorf("migration hash mismatch for %s", migrations[applied].name)
			}
			applied++
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for i := applied; i < len(migrations); i++ {
		m := migrations[i]
		err := transact(ctx, conn, nil, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, string(m.sql)); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO `+table+`(version, sha256, applied_at)
				VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))`, i+1, m.hash[:])
			return err
		})
		if err != nil {
			return fmt.Errorf("apply migration %s: %w", m.name, err)
		}
	}
	return nil
}
