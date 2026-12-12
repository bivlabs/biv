package consent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func TestConsentPersistsAndRejectsStaleAnswers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	open := func() *Store {
		db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		s, err := OpenSQL(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	get := func(kind Kind, decision Decision) Record {
		r, err := s.Get(ctx, Subject{kind, "example.notes"})
		if err != nil || r.Decision != decision {
			t.Fatalf("get %s: %+v, %v; want %s", kind, r, err, decision)
		}
		return r
	}
	missing := get(App, "")
	if err := s.Set(ctx, missing, Allow); err != nil {
		t.Fatal(err)
	}
	s = open()
	get(Site, "")
	first := get(App, Allow)
	if first.CreatedAt.IsZero() || first.CreatedAt != first.UpdatedAt {
		t.Fatal("missing creation revision")
	}
	if err := s.Set(ctx, first, Deny); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []Record{missing, first} {
		if err := s.Set(ctx, stale, Allow); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale consent write: %v", err)
		}
	}
	last := get(App, Deny)
	if first.CreatedAt != last.CreatedAt || !last.UpdatedAt.After(first.UpdatedAt) {
		t.Fatal("update did not preserve creation time and advance revision")
	}
	if err := s.Set(ctx, last, "unknown"); err == nil {
		t.Fatal("accepted invalid decision")
	}
	if _, err := s.Get(ctx, Subject{"unknown", "example.notes"}); err == nil {
		t.Fatal("accepted invalid kind")
	}
}
