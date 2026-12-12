package statefixture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

var startHome = os.Getenv("HOME")

func Stores(t *testing.T, dir string) *stateboot.Stores {
	t.Helper()
	storagecheck.OK(t, os.MkdirAll(dir, 0700))
	home := os.Getenv("HOME")
	if home == startHome {
		home = t.TempDir()
	}
	s, err := stateboot.EngineStores(t.Context(), storagecheck.Database(t, filepath.Join(dir, "state.sqlite")), filepath.Join(home, ".agents", "skills"))
	storagecheck.OK(t, err)
	return s
}
