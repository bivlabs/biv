package server_test

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAPIKeyGoalAssignmentStaysOperatorOnly(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	client := f.register(t, "/", "read", "submit", "control", "billing.api-key")
	record, err := f.engine.Intents.Apply(t.Context(), intents.Change{ID: "paid", RequestID: "paid", Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Inspect fixture"},"caller":{"kind":"agent","id":"fixture"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := f.engine.Policies.Install("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	template := scopedRequest(workspace, "paid")
	template.Auth = provider.APIKey
	pin := record.Reference()
	template.Intent = &pin
	goal, err := f.engine.CreateGoal(t.Context(), core.GoalSpec{RequestID: "paid", Template: template,
		Policy: policy.Selection{SHA256: artifact.SHA256},
		Limits: core.GoalLimits{Runs: 1, ModelCalls: 1, Decisions: 1, Deadline: time.Now().Add(time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	f.call(t, client.Token, "GET", "/v1/goals/"+goal.GoalID, nil, 200)
	assign := core.GoalChange{RequestID: "assign", ExpectedControl: 1, Action: "assign", Reason: "assigned by hand"}
	f.call(t, client.Token, "POST", "/v1/goals/"+goal.GoalID+"/controls", assign, 403)
	f.call(t, f.operator, "POST", "/v1/goals/"+goal.GoalID+"/controls", assign, 201)
}

func createPolicyGoal(t *testing.T, f *capabilityFixture, workspace, id, memoryScope string, sources ...core.RunID) core.GoalEvent {
	t.Helper()
	record, err := f.engine.Intents.Apply(t.Context(), intents.Change{ID: id, RequestID: id, Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Inspect fixture"},"caller":{"kind":"agent","id":"fixture"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := f.engine.Policies.Install("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	template := scopedRequest(workspace, id)
	pin := record.Reference()
	template.Intent, template.MemoryScope = &pin, memoryScope
	goal, err := f.engine.CreateGoal(t.Context(), core.GoalSpec{RequestID: id, Template: template, SourceRuns: sources,
		Policy: policy.Selection{SHA256: artifact.SHA256},
		Limits: core.GoalLimits{Runs: 1, ModelCalls: 1, Decisions: 1, Deadline: time.Now().Add(time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	return goal
}

func TestPolicyCapabilityReadsOnlyItsGoalAndPinnedIntent(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	create := func(id string, sources ...core.RunID) core.GoalEvent {
		t.Helper()
		return createPolicyGoal(t, f, workspace, id, "", sources...)
	}
	plan := waitCapabilityRun(t, f.engine, f.submit(t, f.operator, scopedRequest(workspace, "plan")).ID)
	stray := waitCapabilityRun(t, f.engine, f.submit(t, f.operator, scopedRequest(workspace, "stray")).ID)
	own, other := create("own", plan.ID), create("other")
	issued, release, err := f.store.IssuePolicy(workspace, own.GoalID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f.call(t, issued.Token, "GET", "/v1/goals/"+own.GoalID, nil, 200)
	f.call(t, issued.Token, "GET", "/v1/goals/"+other.GoalID, nil, 403)
	f.call(t, issued.Token, "GET", "/v1/runs/"+string(plan.ID), nil, 200)
	f.call(t, issued.Token, "GET", "/v1/runs/"+string(stray.ID), nil, 403)
	forOther, releaseOther, err := f.store.IssuePolicy(workspace, other.GoalID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseOther()
	f.call(t, forOther.Token, "GET", "/v1/runs/"+string(plan.ID), nil, 403)
	query := "?workspace=" + url.QueryEscape(workspace)
	f.call(t, issued.Token, "GET", "/v1/intents/own"+query+"&revision=0", nil, 200)
	f.call(t, issued.Token, "GET", "/v1/intents/other"+query, nil, 403)
	for _, path := range []string{"/v1/drafts", "/v1/intents", "/v1/queues", "/v1/skills"} {
		f.call(t, issued.Token, "GET", path+query, nil, 403)
	}
	f.call(t, issued.Token, "GET", "/v1/memory?scope=workspace&workspace="+url.QueryEscape(workspace), nil, 200)
	f.call(t, issued.Token, "GET", "/v1/memory?scope=user", nil, 403)
	f.call(t, issued.Token, "POST", "/v1/runs", scopedRequest(workspace, "forbidden"), 403)
	f.call(t, issued.Token, "POST", "/v1/goals/"+own.GoalID+"/controls", core.GoalChange{Action: "pause"}, 403)
	release()
	f.call(t, issued.Token, "GET", "/v1/goals/"+own.GoalID, nil, 401)
}

func TestPolicyCapabilityReadsItsGoalSourcesWhateverTheirMemoryScope(t *testing.T) {
	for _, scope := range []string{"workspace", "all"} {
		t.Run(scope, func(t *testing.T) {
			f := newCapabilityFixture(t, &capabilityBackend{})
			workspace := canonicalTestWorkspace(t)
			submit := func(id, memoryScope string) core.Run {
				t.Helper()
				request := scopedRequest(workspace, id)
				request.Prompt, request.MemoryScope = "agreed plan notes", memoryScope
				run := waitCapabilityRun(t, f.engine, f.submit(t, f.operator, request).ID)
				if run.State != core.Completed {
					t.Fatalf("run %s failed: %s", run.ID, run.Error)
				}
				return run
			}
			plan, foreign, stray := submit("plan", scope), submit("foreign", "user"), submit("stray", "user")
			own := createPolicyGoal(t, f, workspace, "own", scope, plan.ID)
			createPolicyGoal(t, f, workspace, "other", scope, foreign.ID)
			issued, release, err := f.store.IssuePolicy(workspace, own.GoalID, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			f.call(t, issued.Token, "GET", "/v1/runs/"+string(plan.ID), nil, 200)
			f.call(t, issued.Token, "GET", "/v1/runs/"+string(foreign.ID), nil, 403)
			f.call(t, issued.Token, "GET", "/v1/runs/"+string(stray.ID), nil, 403)
			f.call(t, issued.Token, "GET", "/v1/memory?scope=user", nil, 403)
			search := "/v1/memory/conversations?scope=workspace&workspace=" + url.QueryEscape(workspace) + "&q=agreed+plan"
			searched := func(token string) bool {
				t.Helper()
				var result core.ConversationSearch
				if err := json.Unmarshal(f.call(t, token, "GET", search, nil, 200), &result); err != nil {
					t.Fatal(err)
				}
				return slices.ContainsFunc(result.Matches, func(m core.ConversationMatch) bool { return m.RunID == plan.ID })
			}
			if !searched(f.operator) {
				t.Fatal("the operator's search missed the plan")
			}
			if searched(issued.Token) {
				t.Fatal("the policy's conversation search found a run it did not start")
			}
			gate := core.GateRequest{Point: "plan_agreement", Workspace: workspace, MemoryScope: "workspace", RunID: plan.ID}
			want := map[string]int{"workspace": 200, "all": 403}[scope]
			f.call(t, issued.Token, "POST", "/v1/memory/gate", gate, want)
		})
	}
}
