package drafts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestDraftPersistenceIsolationCASAndIdempotence(t *testing.T) {
	withSQLite(t, testDraftPersistence)
}

func testDraftPersistence(t *testing.T, open func() Saver) {
	store := open()
	key := Key{Workspace: "/workspace with spaces & symbols", SessionID: "S1"}
	empty, err := store.Get(t.Context(), key)
	if err != nil || empty.Revision != 0 || empty.Text != "" {
		t.Fatalf("missing draft: %+v %v", empty, err)
	}
	first := Change{Key: key, RequestID: "first", Text: "한글 draft\x00\n  preserve indentation"}
	receipt, err := store.Put(t.Context(), first)
	if err != nil || receipt.Revision != 1 {
		t.Fatalf("first save: %+v %v", receipt, err)
	}
	store = open()
	got, err := store.Get(t.Context(), key)
	if err != nil || got.Text != first.Text || got.Revision != 1 {
		t.Fatalf("reopened draft changed: %+v %v", got, err)
	}
	repeated, err := store.Put(t.Context(), first)
	if err != nil || repeated != receipt {
		t.Fatalf("retry changed its receipt: %+v %v", repeated, err)
	}
	changed := first
	changed.Text = "different"
	if _, err := store.Put(t.Context(), changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused request ID accepted different text: %v", err)
	}
	changed.RequestID = "second"
	if _, err := store.Put(t.Context(), changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision overwrote draft: %v", err)
	}
	for _, other := range []Key{{Workspace: key.Workspace}, {Workspace: "/other", SessionID: key.SessionID}} {
		draft, err := store.Get(t.Context(), other)
		if err != nil || draft.Revision != 0 || draft.Text != "" {
			t.Fatalf("draft crossed workspace/session: %+v %v", draft, err)
		}
	}
}

func TestConcurrentDraftWritersNeverOverwriteEachOtherSilently(t *testing.T) {
	withSQLite(t, testConcurrentWriters)
}

func testConcurrentWriters(t *testing.T, open func() Saver) {
	store := open()
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, id := range []string{"A", "B"} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			_, err := store.Put(t.Context(), Change{Key: Key{Workspace: "/work"}, RequestID: id, Text: id})
			results <- err
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrConflict):
			conflict++
		default:
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("writers: success=%d conflict=%d", success, conflict)
	}
}

func TestClearingDraftRemovesOldContentsButPreservesRevision(t *testing.T) {
	withSQLite(t, testClearDraft)
}

func testClearDraft(t *testing.T, open func() Saver) {
	store := open()
	key := Key{Workspace: "/work", SessionID: "S"}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "save", Text: "private-old-draft"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "clear", ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	store = open()
	record, err := store.Get(t.Context(), key)
	if err != nil || record.Revision != 2 || record.Text != "" {
		t.Fatalf("clear lost revision: %+v %v", record, err)
	}
	if _, err := store.Put(t.Context(), Change{Key: key, RequestID: "stale", Text: "resurrect"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("old revision resurrected a cleared draft: %v", err)
	}
	db := store.(*SQLiteStore).db
	storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM drafts_current WHERE text='private-old-draft'`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatal("clear retained old contents")
		}
		return nil
	}))

}

func TestDraftBoundsAndCancellation(t *testing.T) {
	withSQLite(t, testDraftBoundsAndCancellation)
}

func testDraftBoundsAndCancellation(t *testing.T, open func() Saver) {
	store := open()
	for _, change := range []Change{
		{Key: Key{Workspace: "relative"}, RequestID: "id"},
		{Key: Key{Workspace: "/work", SessionID: "../bad"}, RequestID: "id"},
		{Key: Key{Workspace: "/work"}, RequestID: "../id"},
		{Key: Key{Workspace: "/work"}, RequestID: "id", Text: strings.Repeat("x", MaxText+1)},
		{Key: Key{Workspace: "/work"}, RequestID: "id", Text: string([]byte{0xff})},
	} {
		if _, err := store.Put(t.Context(), change); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid draft accepted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	key := Key{Workspace: "/work"}
	if _, err := store.Put(ctx, Change{Key: key, RequestID: "cancelled", Text: "no"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled save: %v", err)
	}
}

func TestCorruptDraftFile(t *testing.T) {
	dir := t.TempDir()
	storagecheck.OK(t, os.Chmod(dir, 0700))
	key := Key{Workspace: "/work"}
	if err := os.WriteFile(filepath.Join(dir, legacyFilename(key)), []byte(`{"version":1,"draft":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadLegacy(dir); err == nil {
		t.Fatal("corrupt draft silently became empty")
	}
}

func TestReadTextBounds(t *testing.T) {
	for _, text := range []string{string([]byte{0xff}), strings.Repeat("x", MaxText+1)} {
		if _, err := ReadText(strings.NewReader(text)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid editor content accepted: %v", err)
		}
	}
}

func TestClearedScopesDoNotExhaustActiveDraftCapacity(t *testing.T) {
	withSQLite(t, testDraftCapacity)
}

func testDraftCapacity(t *testing.T, open func() Saver) {
	store := open()
	refs := []images.Ref{{ID: strings.Repeat("a", 64), MediaType: "image/png", Bytes: 70, Width: 1, Height: 1}}
	for i := range 128 {
		key := Key{Workspace: "/work", SessionID: fmt.Sprintf("S%d", i)}
		change := Change{Key: key, RequestID: "save", Text: "draft"}
		if i%2 == 0 {
			change.Text, change.Images = "", &refs
		} else if i%3 == 0 {
			change.Text = ""
			change.Intent = &intents.Reference{ID: "intent", Revision: 1, SHA256: strings.Repeat("b", 64)}
		}
		if _, err := store.Put(t.Context(), change); err != nil {
			t.Fatal(err)
		}
	}
	next := Change{Key: Key{Workspace: "/work", SessionID: "next"}, RequestID: "save", Text: "next"}
	if _, err := store.Put(t.Context(), next); !errors.Is(err, ErrConflict) {
		t.Fatalf("active capacity not bounded: %v", err)
	}
	empty := []images.Ref{}
	if _, err := store.Put(t.Context(), Change{Key: Key{Workspace: "/work", SessionID: "S0"},
		RequestID: "clear", ExpectedRevision: 1, Images: &empty}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), next); err != nil {
		t.Fatalf("cleared draft still consumed active capacity: %v", err)
	}
}
