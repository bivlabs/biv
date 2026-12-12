package server_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
)

func TestBrowserPageFeaturesAreAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, "runtime.browser-snapshot.v1") ||
		!slices.Contains(runtime.Features, "runtime.browser-screenshot.v1") ||
		!slices.Contains(runtime.Features, "runtime.browser-local-qa.v1") {
		t.Fatalf("browser capabilities missing: %v %v", runtime.Features, err)
	}
}
