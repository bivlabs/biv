package modelroster

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestStorageCharacterization(t *testing.T) {
	t.Run("sql", func(t *testing.T) { runStorageSuite(t, sqlFixture) })
}

func legacyFixture(t *testing.T, fixture string) (Legacy, LegacyReport, error) {
	dir := t.TempDir()
	if fixture != "fresh" {
		storagecheck.Install(t, "models-roster.initialized", filepath.Join(dir, "models-roster.initialized"))
	}
	if fixture == "populated" {
		for _, name := range []string{"state.json", "default.json", "slots.json"} {
			storagecheck.Install(t, name, filepath.Join(dir, "models-roster", name))
		}
	}
	return ReadLegacy(filepath.Join(dir, ProfileDirectory))
}

func runStorageSuite(t *testing.T, open func(*testing.T, string) (State, error)) {
	fresh, err := open(t, "fresh")
	storagecheck.OK(t, err)
	empty, err := fresh.Get()
	storagecheck.OK(t, err)
	absent, err := fresh.Slots()
	storagecheck.OK(t, err)
	if _, err := open(t, "marker-only"); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("marker without roster: %v", err)
	}
	s, err := open(t, "populated")
	storagecheck.OK(t, err)
	models, err := s.Get()
	storagecheck.OK(t, err)
	pin, err := s.Default()
	storagecheck.OK(t, err)
	slots, err := s.Slots()
	storagecheck.OK(t, err)
	storagecheck.Golden(t, map[string]any{"fresh": empty, "missing_slots": absent, "models": models, "cleared_default": pin, "slots": slots})
}
