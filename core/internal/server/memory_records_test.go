package server_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestOwnerInputOnlyFromTheOwnersClient(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "control", "memory.workspace.write")
	agent := f.register(t, workspace, "read", "submit", "control", "memory.workspace.write")
	marked := func(id string) core.Request {
		request := scopedRequest(workspace, id)
		request.OwnerInput = &core.OwnerInput{}
		return request
	}
	f.call(t, agent.Token, http.MethodPost, "/v1/runs", marked("agent-marked"), http.StatusForbidden)
	f.call(t, f.operator, http.MethodPost, "/v1/runs", marked("operator-marked"), http.StatusForbidden)
	run := f.submit(t, owner.Token, marked("owner-marked"))
	if settled := waitCapabilityRun(t, f.engine, run.ID); settled.State != core.Completed {
		t.Fatalf("owner run failed: %s", settled.Error)
	}
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(events, func(e core.Event) bool { return e.Kind == "message" && e.Owner != nil }) {
		t.Fatal("the owner's prompt was not marked as commander input")
	}
	interjection := core.Instruction{RequestID: "interject", Text: "stop", OwnerInput: &core.OwnerInput{}}
	f.call(t, agent.Token, http.MethodPost, "/v1/runs/"+string(run.ID)+"/instructions", interjection, http.StatusForbidden)
	followUp := marked("queued")
	queued := core.QueueChange{Request: &followUp}
	queued.Workspace = workspace
	f.call(t, agent.Token, http.MethodPost, "/v1/queues", queued, http.StatusForbidden)
	note := core.GoalChange{RequestID: "note", Action: "note", Reason: "also this", OwnerInput: &core.OwnerInput{}}
	f.call(t, agent.Token, http.MethodPost, "/v1/goals/missing/controls", note, http.StatusForbidden)
	f.call(t, owner.Token, http.MethodPost, "/v1/goals", core.GoalSpec{Template: marked("goal")}, http.StatusForbidden)
	identity := scopedRequest(workspace, "identity-default")
	identity.IdentityDefault = "I am a careful builder."
	f.call(t, agent.Token, http.MethodPost, "/v1/runs", identity, http.StatusForbidden)
	f.call(t, f.operator, http.MethodPost, "/v1/runs", identity, http.StatusForbidden)
	f.call(t, agent.Token, http.MethodPost, "/v1/goals", core.GoalSpec{Template: identity}, http.StatusForbidden)
	f.call(t, f.operator, http.MethodPost, "/v1/goals", core.GoalSpec{Template: identity}, http.StatusForbidden)
	identityRun := f.submit(t, owner.Token, identity)
	if run := waitCapabilityRun(t, f.engine, identityRun.ID); run.State != core.Completed {
		t.Fatal(run.Error)
	}

	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", http.MethodGet, "/v1/capabilities", nil, http.StatusOK), &info); err != nil ||
		!slices.Contains(info.Features, server.MemoryRecordsFeature) {
		t.Fatalf("typed memory feature is not advertised: %+v %v", info.Features, err)
	}
	for _, feature := range []string{server.MemoryIdentityFeature, server.MemorySelfLessonsFeature, server.GoalAARFeature, server.GoalAARSelfTargetsFeature} {
		if !slices.Contains(info.Features, feature) {
			t.Fatalf("missing capability %s", feature)
		}
	}
	f.call(t, owner.Token, http.MethodPost, "/v1/memory/proposals", core.MemoryDecisionRequest{RunID: run.ID}, http.StatusBadRequest)
	f.call(t, agent.Token, http.MethodPost, "/v1/memory/proposals", core.MemoryDecisionRequest{RunID: "missing"}, http.StatusForbidden)
}
