package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestMemoryGatePointsAreRefusedFromClients(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "control", "memory.user.read", "memory.workspace.read")
	agent := f.register(t, workspace, "read", "submit", "control", "memory.workspace.read")
	for i, token := range []string{owner.Token, agent.Token} {
		request := scopedRequest(workspace, "gated-"+string(rune('a'+i)))
		request.MemoryGate = &core.RunMemoryGate{Point: "detour_return"}
		body := f.call(t, token, http.MethodPost, "/v1/runs", request, http.StatusBadRequest)
		if !strings.Contains(string(body), "memory_gate is set only by a goal's policy") {
			t.Fatalf("refusal: %s", body)
		}
		request.Goal = &core.GoalReference{ID: "G1", OperationID: "op1"}
		f.call(t, token, http.MethodPost, "/v1/runs", request, http.StatusBadRequest)
	}
	if runs := f.engine.List(); len(runs) != 0 {
		t.Fatalf("a gated client run was admitted: %+v", runs)
	}

	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.MemoryGatePointsFeature) ||
		!slices.Contains(info.Features, server.MemoryControlsFeature) ||
		!slices.Contains(info.Features, server.MemoryDetourReturnFeature) {
		t.Fatalf("memory gate features are not advertised: %+v %v", info.Features, err)
	}
}
