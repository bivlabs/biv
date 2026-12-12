package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/server"
)

func TestGuardedActionsAreAdvertisedAndAdmitted(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime struct {
		Features []string `json:"features"`
	}
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.GuardedActionsFeature) {
		t.Fatalf("features %v: %v", runtime.Features, err)
	}
	guarded := scopedRequest(canonicalTestWorkspace(t), "guarded")
	guarded.ApprovalPolicy, guarded.Unattended = "guarded", true
	f.call(t, f.operator, "POST", "/v1/runs", guarded, http.StatusAccepted)
	ask := scopedRequest(canonicalTestWorkspace(t), "ask-unattended")
	ask.ApprovalPolicy, ask.Unattended = "ask", true
	f.call(t, f.operator, "POST", "/v1/runs", ask, http.StatusBadRequest)
}
