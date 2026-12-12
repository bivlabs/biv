package screen

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"
)

func TestDraftsDefaultFolderIsBivDraftsWhateverXDGSays(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	name := fmt.Sprintf("%x", sha256.Sum256([]byte("drafts-thread")))
	path, err := draftFile("", "drafts-thread")
	if want := filepath.Join(home, ".biv", "drafts", name); err != nil || path != want {
		t.Fatalf("got %q, %v; want %q", path, err, want)
	}
	chosen := t.TempDir()
	if path, err := draftFile(chosen, "drafts-thread"); err != nil || path != filepath.Join(chosen, name) {
		t.Fatalf("a chosen folder was not kept: %q, %v", path, err)
	}
}
