package access

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func SQLGenerationForTest(t *testing.T, m *Manager) storagecheck.Generation {
	t.Helper()
	observer := *m.store.(*sqlStore)
	seed, exists, err := observer.envelope.readEnvelope()
	storagecheck.OK(t, err)
	if !exists {
		t.Fatal("missing fixture envelope")
	}
	encode := func(d controlData) []byte { raw, err := json.Marshal(d); storagecheck.OK(t, err); return raw }
	return storagecheck.Generation{Original: encode(seed), Read: func() []byte { d, _, err := observer.load(); storagecheck.OK(t, err); return encode(d) }, Restore: func() { _, _, err := observer.load(); storagecheck.OK(t, err); storagecheck.OK(t, observer.save(seed)) }}
}
