package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestMemoryBundleServerStampsTheAgentClient(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "control", "memory.user.read", "memory.workspace.read")
	agent := f.register(t, workspace, "read", "submit", "control", "memory.user.read", "memory.workspace.read")
	claimed := scopedRequest(workspace, "owner-claims-agent")
	claimed.MemoryScope, claimed.AgentClient = "all", true
	hidden := scopedRequest(workspace, "agent-hides")
	hidden.MemoryScope = "all"
	ownerRun := f.submit(t, owner.Token, claimed)
	agentRun := f.submit(t, agent.Token, hidden)
	operatorRun := f.submit(t, f.operator, func() core.Request {
		request := scopedRequest(workspace, "operator-claims-agent")
		request.AgentClient = true
		return request
	}())
	if ownerRun.Request.AgentClient || !agentRun.Request.AgentClient || operatorRun.Request.AgentClient {
		t.Fatalf("agent_client came from the body: owner=%v agent=%v operator=%v",
			ownerRun.Request.AgentClient, agentRun.Request.AgentClient, operatorRun.Request.AgentClient)
	}
	for _, run := range []core.Run{ownerRun, agentRun, operatorRun} {
		if settled := waitCapabilityRun(t, f.engine, run.ID); settled.State != core.Completed {
			t.Fatalf("run %s failed: %s", run.ID, settled.Error)
		}
	}
	_, events, _, err := f.engine.Snapshot(agentRun.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(events, func(e core.Event) bool { return e.Bundle != nil }); i < 0 || events[i].Bundle.Caller != "agent" {
		t.Fatal("the agent client's run did not load an agent bundle")
	}
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.MemoryBundleFeature) {
		t.Fatalf("memory bundle feature is not advertised: %+v %v", info.Features, err)
	}
}
