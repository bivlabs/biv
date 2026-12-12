package quota

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestStorageCharacterization(t *testing.T) {
	t.Run("sql", func(t *testing.T) { runStorageSuite(t, sqlFixture) })
}

func runStorageSuite(t *testing.T, open func(*testing.T) Recorder) {
	s := open(t)
	latest, err := s.List()
	storagecheck.OK(t, err)
	routes, err := s.Routing()
	storagecheck.OK(t, err)
	storagecheck.OK(t, s.Record(Status{Provider: "openai", Auth: "oauth", BindingID: "one", Source: "response", ObservedAt: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), Windows: []Window{{Name: "short", UsedPercent: 11}}}))
	after, err := s.Routing()
	storagecheck.OK(t, err)
	storagecheck.Golden(t, map[string]any{"list": latest, "routing": routes, "routing_at_reset_observation": after})
}
