package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestMemoryRecallRawSearchAndGateRoutes(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "control", "memory.user.read", "memory.workspace.read")
	agent := f.register(t, workspace, "read", "submit", "control", "memory.workspace.read")
	ownerRequest := scopedRequest(workspace, "owner-train")
	ownerRequest.Prompt = "owner notes on the release train"
	agentRequest := scopedRequest(workspace, "agent-train")
	agentRequest.Prompt = "agent notes on the release train"
	ownerRun, agentRun := f.submit(t, owner.Token, ownerRequest), f.submit(t, agent.Token, agentRequest)
	for _, run := range []core.Run{ownerRun, agentRun} {
		if settled := waitCapabilityRun(t, f.engine, run.ID); settled.State != core.Completed {
			t.Fatalf("run %s failed: %s", run.ID, settled.Error)
		}
	}
	search := "/v1/memory/conversations?scope=workspace&workspace=" + url.QueryEscape(workspace) + "&q=release+train"
	runsOf := func(token string) []core.RunID {
		var result core.ConversationSearch
		if err := json.Unmarshal(f.call(t, token, http.MethodGet, search, nil, http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		var runs []core.RunID
		for _, match := range result.Matches {
			if !slices.Contains(runs, match.RunID) {
				runs = append(runs, match.RunID)
			}
		}
		return runs
	}
	if got := runsOf(agent.Token); !slices.Equal(got, []core.RunID{agentRun.ID}) {
		t.Fatalf("an agent client searched beyond its own runs: %v", got)
	}
	if got := runsOf(owner.Token); len(got) != 2 {
		t.Fatalf("the owner's search missed runs: %v", got)
	}
	f.call(t, agent.Token, http.MethodGet, "/v1/memory/conversations?scope=all&workspace="+url.QueryEscape(workspace)+"&q=release",
		nil, http.StatusForbidden)

	gate := core.GateRequest{Point: "plan_agreement", Workspace: workspace, MemoryScope: "workspace"}
	var recall core.GateRecall
	if err := json.Unmarshal(f.call(t, agent.Token, http.MethodPost, "/v1/memory/gate", gate, http.StatusOK), &recall); err != nil ||
		recall.Point != "plan_agreement" {
		t.Fatalf("gate recall: %+v %v", recall, err)
	}
	for _, scope := range []string{"user", "all"} {
		gate.MemoryScope = scope
		f.call(t, agent.Token, http.MethodPost, "/v1/memory/gate", gate, http.StatusForbidden)
	}

	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.MemoryRecallFeature) {
		t.Fatalf("memory recall feature is not advertised: %+v %v", info.Features, err)
	}
}
