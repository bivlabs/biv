package sqlite

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"embed"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

//go:embed testdata/*.sql
var fixtures embed.FS

func TestMigrateAndReopen(t *testing.T) {
	db, path := database(t, Options{})
	files, err := fs.Sub(fixtures, "testdata")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := Migrate(ctx, db, files); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"0001_items.sql", "0002_seed.sql"} {
		body, err := fs.ReadFile(files, name)
		if err != nil {
			t.Fatal(err)
		}
		want := sha256.Sum256(body)
		var hash []byte
		var timestamp string
		if err := db.readers.QueryRowContext(ctx, "SELECT sha256, applied_at FROM schema_migrations WHERE version=?", i+1).Scan(&hash, &timestamp); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(hash, want[:]) || timestamp == "" {
			t.Fatalf("invalid receipt for %s: %x %q", name, hash, timestamp)
		}
	}
	if _, err := db.writer.ExecContext(ctx, `CREATE TRIGGER immutable BEFORE UPDATE ON schema_migrations
		BEGIN SELECT RAISE(ABORT, 'receipt updated'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := Migrate(ctx, reopened, files); err != nil {
		t.Fatal(err)
	}
	var value, receipts, strict int
	if err := reopened.readers.QueryRowContext(ctx, `SELECT (SELECT value FROM items),
		(SELECT count(*) FROM schema_migrations), (SELECT strict FROM pragma_table_list WHERE name='schema_migrations')`).Scan(&value, &receipts, &strict); err != nil {
		t.Fatal(err)
	}
	if value != 42 || receipts != 2 || strict != 1 {
		t.Fatalf("reopened: value %d, receipts %d, strict %d", value, receipts, strict)
	}
}

func TestMigrateRejectsInvalidHistory(t *testing.T) {
	for _, problem := range []string{"gap", "hash mismatch", "newer schema", "history gap"} {
		t.Run(problem, func(t *testing.T) {
			db, _ := database(t, Options{})
			ctx := t.Context()
			files := fstest.MapFS{"0001_first.sql": {Data: []byte("SELECT 1")}, "0002_second.sql": {Data: []byte("SELECT 2")}}
			if err := Migrate(ctx, db, files); err != nil {
				t.Fatal(err)
			}
			switch problem {
			case "gap":
				files["0003_third.sql"] = files["0002_second.sql"]
				delete(files, "0002_second.sql")
			case "hash mismatch":
				files["0001_first.sql"].Data = []byte("SELECT 3")
			case "newer schema":
				delete(files, "0002_second.sql")
			case "history gap":
				if _, err := db.writer.ExecContext(ctx, "DELETE FROM schema_migrations WHERE version=1"); err != nil {
					t.Fatal(err)
				}
			}
			if err := Migrate(ctx, db, files); err == nil || !strings.Contains(err.Error(), problem) {
				t.Fatalf("got %v, want %q", err, problem)
			}
		})
	}
}

func TestFailedMigrationRollsBackOnlyItsVersion(t *testing.T) {
	db, _ := database(t, Options{})
	files := fstest.MapFS{
		"0001_items.sql": {Data: []byte("CREATE TABLE items(x)")},
		"0002_seed.sql":  {Data: []byte("INSERT INTO items VALUES(1); INSERT INTO missing VALUES(2)")},
	}
	ctx := t.Context()
	if err := Migrate(ctx, db, files); err == nil || !strings.Contains(err.Error(), "0002_seed.sql") {
		t.Fatalf("expected second migration failure, got %v", err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var receipts, items int
		err := tx.QueryRow("SELECT (SELECT count(*) FROM schema_migrations), (SELECT count(*) FROM items)").Scan(&receipts, &items)
		if err == nil && (receipts != 1 || items != 0) {
			t.Errorf("after failure: receipts %d, items %d; want 1 and 0", receipts, items)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateSetsShareOneDatabase(t *testing.T) {
	db, _ := database(t, Options{})
	ctx := t.Context()
	first := fstest.MapFS{"0001_a.sql": {Data: []byte("CREATE TABLE a(x INTEGER) STRICT;")},
		"0002_a.sql": {Data: []byte("INSERT INTO a VALUES (1);")}}
	second := fstest.MapFS{"0001_b.sql": {Data: []byte("CREATE TABLE b(x INTEGER) STRICT;")}}
	for range 2 {
		if err := MigrateSet(ctx, db, "first", first); err != nil {
			t.Fatal(err)
		}
		if err := MigrateSet(ctx, db, "second", second); err != nil {
			t.Fatal(err)
		}
	}
	var a, b, rows int
	if err := db.readers.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM schema_migrations_first),
		(SELECT count(*) FROM schema_migrations_second), (SELECT count(*) FROM a)`).Scan(&a, &b, &rows); err != nil {
		t.Fatal(err)
	}
	if a != 2 || b != 1 || rows != 1 {
		t.Fatalf("receipts first %d, second %d, rows %d", a, b, rows)
	}
	changed := fstest.MapFS{"0001_b.sql": {Data: []byte("CREATE TABLE b(y INTEGER) STRICT;")}}
	if err := MigrateSet(ctx, db, "second", changed); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("changed script in one set: %v", err)
	}
	for _, name := range []string{"", "Upper", "a-b", "x; DROP TABLE a", strings.Repeat("a", 32)} {
		if err := MigrateSet(ctx, db, name, first); err == nil {
			t.Fatalf("set name %q accepted", name)
		}
	}
}
