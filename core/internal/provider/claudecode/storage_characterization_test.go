package claudecode

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type settingsFixture struct {
	install func(string)
	read    func() (Settings, error)
	open    func() (*Route, error)
}

func TestStorageCharacterization(t *testing.T) {
	t.Run("sql", func(t *testing.T) { runStorageSuite(t, sqlFixture) })
}

func runStorageSuite(t *testing.T, open func(*testing.T) settingsFixture) {
	f := open(t)
	missing, err := f.read()
	storagecheck.OK(t, err)
	f.install("biv-core-route.json")
	enabled, err := f.read()
	storagecheck.OK(t, err)
	for _, name := range []string{"malformed.json", "no-executable.json"} {
		f.install(name)
		s, err := f.read()
		if err == nil || s.Enabled {
			t.Fatalf("%s was not refused", name)
		}
		route, err := f.open()
		if route != nil {
			storagecheck.OK(t, route.Close())
		}
		if route != nil || err == nil {
			t.Fatalf("startup accepted %s", name)
		}
	}
	storagecheck.Golden(t, map[string]Settings{"missing": missing, "configured": enabled})
}
