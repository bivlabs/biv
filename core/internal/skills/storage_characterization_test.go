package skills

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestStorageCharacterization(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { runStorageSuite(t, sqlStorageFixture) })
}

func legacyCatalog(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	storagecheck.Install(t, "skills-catalog.initialized", filepath.Join(dir, "skills-catalog.initialized"))
	storagecheck.Install(t, "state.json", filepath.Join(dir, "skills-catalog", "state.json"))
	path := filepath.Join(dir, "skills-catalog", "folders.json")
	storagecheck.Install(t, "folders.json", path)
	return filepath.Dir(path)
}

func runStorageSuite(t *testing.T, open func(*testing.T) (Catalog, func())) {
	c, makeUnsafe := open(t)
	state, err := c.storage().configuration()
	storagecheck.OK(t, err)
	packs, err := c.PackRoots()
	storagecheck.OK(t, err)
	prior, err := c.Reload(t.Context(), ReloadRequest{Workspace: "/work", RequestID: "clear", ApprovedRoots: []Root{}})
	storagecheck.OK(t, err)
	if _, err := c.Reload(t.Context(), ReloadRequest{Workspace: "/work", RequestID: "clear", ExpectedRevision: 2, ApprovedRoots: []Root{}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed input replayed a receipt: %v", err)
	}
	decisions := map[string]string{}
	for _, folder := range []string{"/work", "/declined", "/missing"} {
		v, err := c.folderDecision(folder)
		storagecheck.OK(t, err)
		decisions[folder] = v
	}
	storagecheck.Golden(t, map[string]any{"roots": state.Workspaces["/work"].Roots, "revision": state.Workspaces["/work"].Revision, "packs": packs, "historical_receipt": prior, "folder_decisions": decisions})
	makeUnsafe()
	if _, err := c.folderDecision("/work"); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("unsafe folder decisions: %v", err)
	}
}
