package drafts

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestStorageCharacterization(t *testing.T) {
	fixtureDir := func(t *testing.T) string {
		dir := filepath.Join(t.TempDir(), "drafts")
		const name = "7eec9a00e87c0ab16b441b0a555544575ffb93f377f8a044bcddb1c4a7c60cac.json"
		storagecheck.Install(t, name, filepath.Join(dir, name))
		return dir
	}
	t.Run("sqlite", func(t *testing.T) {
		runStorageSuite(t, func(t *testing.T) Saver {
			legacy, _, err := ReadLegacy(fixtureDir(t))
			storagecheck.OK(t, err)
			path := sqlTestPath(t)
			s := openTestSQLite(t, path)
			storagecheck.OK(t, ImportLegacy(t.Context(), s.db, legacy))
			storagecheck.OK(t, s.db.Close())
			return openTestSQLite(t, path)
		})
	})
}

func runStorageSuite(t *testing.T, open func(*testing.T) Saver) {
	synctest.Test(t, func(t *testing.T) {
		s := open(t)
		key := Key{Workspace: "/work", SessionID: "chat"}
		current, err := s.Get(t.Context(), key)
		storagecheck.OK(t, err)
		first := Change{Key: key, RequestID: "first", Text: "first"}
		prior, err := s.Put(t.Context(), first)
		storagecheck.OK(t, err)
		for rev := uint64(2); rev < 32; rev++ {
			edit, err := s.Put(t.Context(), Change{Key: key, RequestID: fmt.Sprintf("edit-%d", rev), ExpectedRevision: rev, Text: "later"})
			storagecheck.OK(t, err)
			if !edit.UpdatedAt.Equal(time.Now()) {
				t.Fatalf("edit timestamp %v differs from fixed clock %v", edit.UpdatedAt, time.Now())
			}
		}
		retained, err := s.Put(t.Context(), first)
		storagecheck.OK(t, err)
		if retained != prior {
			t.Fatal("old receipt changed while retained")
		}
		_, err = s.Put(t.Context(), Change{Key: key, RequestID: "last", ExpectedRevision: 32, Text: "last"})
		storagecheck.OK(t, err)
		if _, err := s.Put(t.Context(), first); !errors.Is(err, ErrConflict) {
			t.Fatalf("evicted retry: %v", err)
		}
		refs := current.Images
		next, err := s.Put(t.Context(), Change{Key: key, RequestID: "attach", ExpectedRevision: 1, Text: "current", Images: &refs})
		storagecheck.OK(t, err)
		storagecheck.Golden(t, map[string]any{"current": current, "oldest_at_capacity": retained, "oldest_after_eviction": next})
	})
}
