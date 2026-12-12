package memory

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func filesWithText(t *testing.T, path, text string) []string {
	t.Helper()
	var found []string
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, err := os.ReadFile(path + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		storagecheck.OK(t, err)
		if bytes.Contains(raw, []byte(text)) {
			found = append(found, filepath.Base(path)+suffix)
		}
	}
	return found
}

func TestSQLErasePurgesManagedFiles(t *testing.T) {
	for _, recovery := range []string{"immediate", "reopen", "retry"} {
		t.Run(recovery, func(t *testing.T) {
			ctx := testContext(t)
			dir := t.TempDir()
			storagecheck.OK(t, os.Chmod(dir, 0700))
			path := filepath.Join(dir, "state.sqlite")
			db, err := sqlite.Open(ctx, path, sqlite.Options{})
			storagecheck.OK(t, err)
			defer db.Close()
			store, err := OpenSQL(ctx, db)
			storagecheck.OK(t, err)
			defer store.Close()
			needle := rand.Text()
			change := Change{Key: Key{Scope: "user", ID: "note"}, RequestID: "first",
				Content: strings.Repeat(needle+"界界界界界界界界界界界界界界界界", 500)}
			owner := Origin{Kind: "owner"}
			first, err := store.Apply(ctx, change, owner)
			storagecheck.OK(t, err)
			storagecheck.OK(t, db.Checkpoint(ctx))
			change.ExpectedRevision, change.RequestID = first.Revision, "second"
			_, err = store.Apply(ctx, change, owner)
			storagecheck.OK(t, err)
			if got := filesWithText(t, path, needle); !slices.Equal(got, []string{"state.sqlite", "state.sqlite-wal"}) {
				t.Fatalf("before erase, expected plaintext in main and WAL; found in %v", got)
			}
			req := EraseRequest{Keys: []Key{change.Key}, Origin: owner, RequestID: "erase"}
			if recovery != "immediate" {
				release := pinMemorySnapshot(t, ctx, db)
				defer release()
				blocked, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				entries, err := store.Erase(blocked, req)
				cancel()
				if len(entries) != 0 || !errors.Is(err, ErrUncertain) || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("pinned erase: %v entries, error %v", len(entries), err)
				}
				if _, err := store.Get(change.Key); !errors.Is(err, ErrUncertain) {
					t.Fatalf("served an unconfirmed erase: %v", err)
				}
				if got := filesWithText(t, path, needle); len(got) == 0 {
					t.Fatal("old snapshot no longer pins the plaintext")
				}
				release()
				if recovery == "reopen" {
					storagecheck.OK(t, store.Close())
					store, err = OpenSQL(ctx, db)
					storagecheck.OK(t, err)
					defer store.Close()
					if got := filesWithText(t, path, needle); len(got) != 0 {
						t.Fatalf("reopen served before purge: %v", got)
					}
				}
			}
			entries, err := store.Erase(ctx, req)
			storagecheck.OK(t, err)
			if len(entries) != 1 || !entries[0].Erased || entries[0].Revision != 3 {
				t.Fatalf("expected the single committed tombstone: %+v", entries)
			}
			storagecheck.OK(t, db.Read(ctx, func(tx *sql.Tx) error {
				var free, pending int
				err := tx.QueryRowContext(ctx, `SELECT freelist_count, (SELECT count(*) FROM memory_pending_purge) FROM pragma_freelist_count`).Scan(&free, &pending)
				if err == nil && (free == 0 || pending != 0) {
					t.Errorf("free pages = %d, pending purges = %d", free, pending)
				}
				return err
			}))
			if got := filesWithText(t, path, needle); len(got) != 0 {
				t.Fatalf("erase reported success with plaintext in %v", got)
			}
			storagecheck.OK(t, store.Close())
			storagecheck.OK(t, db.Close())
			if got := filesWithText(t, path, needle); len(got) != 0 {
				t.Fatalf("plaintext after close in %v", got)
			}
		})
	}
}

func pinMemorySnapshot(t *testing.T, ctx context.Context, db *sqlite.DB) func() {
	t.Helper()
	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- db.Read(ctx, func(tx *sql.Tx) error {
			var rev int
			if err := tx.QueryRowContext(ctx, "SELECT max(rev) FROM memory_event").Scan(&rev); err != nil {
				return err
			}
			close(ready)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("pin snapshot: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return sync.OnceFunc(func() { close(release); storagecheck.OK(t, <-done) })
}

func TestSQLEraseRecordsSharingSentinel(t *testing.T) {
	ctx := testContext(t)
	dir := t.TempDir()
	storagecheck.OK(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "state.sqlite")
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	storagecheck.OK(t, err)
	defer db.Close()
	store, err := OpenSQL(ctx, db)
	storagecheck.OK(t, err)
	defer store.Close()
	needle := rand.Text()
	content := strings.Repeat(needle+"界界界界界界界界界界界界界界界界", 500)
	owner := Origin{Kind: "owner"}
	first, second := Key{Scope: "user", ID: "first"}, Key{Scope: "user", ID: "second"}
	for _, key := range []Key{first, second} {
		_, err := store.Apply(ctx, Change{Key: key, RequestID: key.ID, Content: content}, owner)
		storagecheck.OK(t, err)
	}
	erase := func(key Key) {
		t.Helper()
		_, err := store.Erase(ctx, EraseRequest{Keys: []Key{key}, RequestID: "erase-" + key.ID, Origin: owner})
		storagecheck.OK(t, err)
	}
	erase(first)
	live, err := store.Get(second)
	storagecheck.OK(t, err)
	if live.Erased || live.Content != content || !slices.Contains(filesWithText(t, path, needle), "state.sqlite") {
		t.Fatal("first erase did not preserve the other record's plaintext")
	}
	erase(second)
	if got := filesWithText(t, path, needle); len(got) != 0 {
		t.Fatalf("last erase left shared plaintext in %v", got)
	}
	storagecheck.OK(t, store.Close())
	storagecheck.OK(t, db.Close())
	if got := filesWithText(t, path, needle); len(got) != 0 {
		t.Fatalf("shared plaintext after close in %v", got)
	}
}
