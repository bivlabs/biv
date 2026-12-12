package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func database(t *testing.T, opt Options) (*DB, string) {
	t.Helper()
	path := filepath.Join(privateDir(t), "store?_pragma=foreign_keys(OFF)#%.sqlite")
	db, err := Open(t.Context(), path, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db, path
}

func TestConnectionSettings(t *testing.T) {
	db, path := database(t, Options{Readers: 3})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, test := range []struct {
		name string
		pool *sql.DB
		n    int
	}{{"writer", db.writer, 1}, {"reader", db.readers, 3}} {
		for i := range test.n {
			conn, err := test.pool.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			expected := map[string]string{"journal_mode": "wal", "foreign_keys": "1", "busy_timeout": "2500", "synchronous": "2", "secure_delete": "1"}
			if runtime.GOOS == "darwin" {
				expected["fullfsync"], expected["checkpoint_fullfsync"] = "1", "1"
			}
			for name, want := range expected {
				var got string
				if err := conn.QueryRowContext(ctx, "PRAGMA "+name).Scan(&got); err != nil || got != want {
					t.Fatalf("%s %d PRAGMA %s: got %q, want %q, err %v", test.name, i, name, got, want, err)
				}
			}
			if test.name == "reader" {
				if _, err := conn.ExecContext(ctx, "CREATE TABLE forbidden(x)"); err == nil || !strings.Contains(err.Error(), "readonly") {
					t.Fatalf("reader wrote to main database or wrong error: %v", err)
				}
			}
			t.Logf("%s %d: %v", test.name, i, expected)
		}
		if got := test.pool.Stats().MaxOpenConnections; got != test.n {
			t.Fatalf("%s connection limit %d, want %d", test.name, got, test.n)
		}
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		fi, err := os.Lstat(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode() != 0600 {
			t.Errorf("database%s mode %v, want 0600", suffix, fi.Mode())
		}
	}
}

func TestReaderEnforcesForeignKeys(t *testing.T) {
	db, _ := database(t, Options{})
	err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TEMP TABLE parent(id INTEGER PRIMARY KEY);
			CREATE TEMP TABLE child(p INTEGER REFERENCES parent(id));
			INSERT INTO parent VALUES(1); INSERT INTO child VALUES(1)`); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO child VALUES(2)")
		if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return fmt.Errorf("missing FK violation on reader: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckpointRefusesPinnedFrames(t *testing.T) {
	db, path := database(t, Options{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := db.writer.ExecContext(ctx, "CREATE TABLE items(x); INSERT INTO items VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.readers.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var x int
	if err := tx.QueryRowContext(ctx, "SELECT x FROM items").Scan(&x); err != nil {
		t.Fatal(err)
	}
	if _, err := db.writer.ExecContext(ctx, "UPDATE items SET x=2"); err != nil {
		t.Fatal(err)
	}
	bounded, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if err := db.Checkpoint(bounded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pinned checkpoint: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := db.Checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("successful checkpoint left a %d-byte WAL", info.Size())
	}
	var timeout int
	if err := db.writer.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 2500 {
		t.Fatalf("writer busy_timeout after checkpoint: %d, %v", timeout, err)
	}
}

func TestWALSnapshot(t *testing.T) {
	db, _ := database(t, Options{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE items(x); INSERT INTO items VALUES(1)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	count := func(tx *sql.Tx, want int) error {
		var got int
		if err := tx.QueryRow("SELECT count(*) FROM items").Scan(&got); err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("count %d, want %d", got, want)
		}
		return nil
	}
	snapshot, committed := make(chan struct{}), make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- db.Read(ctx, func(tx *sql.Tx) error {
			if err := count(tx, 1); err != nil {
				return err
			}
			close(snapshot)
			select {
			case <-committed:
				return count(tx, 1)
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-snapshot:
	case err := <-finished:
		t.Fatalf("failed to establish snapshot: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO items VALUES(2)")
		return err
	})
	close(committed)
	if err := errors.Join(err, <-finished); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error { return count(tx, 2) }); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesUnsafePaths(t *testing.T) {
	for _, what := range []string{"db symlink", "wal symlink", "wide directory", "wide file", "non-regular file"} {
		t.Run(what, func(t *testing.T) {
			dir := privateDir(t)
			path := filepath.Join(dir, "db")
			var err error
			switch what {
			case "db symlink":
				err = os.Symlink("absent", path)
			case "wal symlink":
				err = os.Symlink("absent", path+"-wal")
			case "wide directory":
				err = os.Chmod(dir, 0755)
			case "wide file":
				err = os.WriteFile(path, nil, 0600)
				if err == nil {
					err = os.Chmod(path, 0644)
				}
			case "non-regular file":
				err = os.Mkdir(path, 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			db, err := Open(t.Context(), path, Options{})
			if db != nil {
				db.Close()
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("got %v, want permission error", err)
			}
		})
	}
}

func TestWriteIsImmediateAndCloseIsIdempotent(t *testing.T) {
	db, path := database(t, Options{})
	ctx := t.Context()
	if db.readers.Stats().MaxOpenConnections != 2 {
		t.Fatal("default reader limit is not two")
	}
	other, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := db.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := other.writer.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	called := false
	err = other.Write(ctx, func(*sql.Tx) error { called = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "locked") || called {
		t.Fatalf("second writer: callback ran=%v, error=%v", called, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestKoreanTrigram(t *testing.T) {
	db, _ := database(t, Options{})
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE VIRTUAL TABLE docs USING fts5(text, tokenize='trigram');
			INSERT INTO docs VALUES('기록 검색창')`); err != nil {
			return err
		}
		var version string
		var three, two, substring int
		err := tx.QueryRow(`SELECT sqlite_version(),
			(SELECT count(*) FROM docs WHERE docs MATCH '"검색창"'),
			(SELECT count(*) FROM docs WHERE docs MATCH '"검색"'),
			(SELECT count(*) FROM docs WHERE instr(text,'검색')>0)`).Scan(&version, &three, &two, &substring)
		if err != nil {
			return err
		}
		t.Logf("SQLite %s: trigram(검색창)=%d trigram(검색)=%d instr(검색)=%d", version, three, two, substring)
		if version != "3.54.1" || three != 1 || two != 0 || substring != 1 {
			return fmt.Errorf("unexpected SQLite version or Korean search counts: %s %d %d %d", version, three, two, substring)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
