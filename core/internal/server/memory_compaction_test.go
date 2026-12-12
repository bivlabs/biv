package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
)

func TestMemoryCompactionFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.MemoryCompactionFeature) {
		t.Fatalf("memory compaction feature is not advertised: %+v %v", info.Features, err)
	}
}
