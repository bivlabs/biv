package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/server"
)

func registerAgent(t *testing.T, f *capabilityFixture, id, workspace string, limits control.Limits, grants ...string) control.Issued {
	t.Helper()
	input := control.Registration{RequestID: id, ClientName: "agent-" + id, Workspaces: []string{workspace},
		Grants: grants, ExpiresAt: time.Now().UTC().Add(time.Hour), Limits: limits}
	var issued control.Issued
	if err := json.Unmarshal(f.call(t, f.operator, http.MethodPost, "/v1/client-sessions", input, http.StatusCreated), &issued); err != nil {
		t.Fatal(err)
	}
	return issued
}

func clientGoalSpec(t *testing.T, f *capabilityFixture, workspace, id string) core.GoalSpec {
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
	template.Intent = &pin
	return core.GoalSpec{RequestID: id, Template: template, Policy: policy.Selection{SHA256: artifact.SHA256},
		Limits: core.GoalLimits{Runs: 1, ModelCalls: 1, Decisions: 1, Deadline: time.Now().Add(time.Hour)}}
}

func createClientGoal(t *testing.T, f *capabilityFixture, token string, spec core.GoalSpec) core.Goal {
	t.Helper()
	var event core.GoalEvent
	if err := json.Unmarshal(f.call(t, token, http.MethodPost, "/v1/goals", spec, http.StatusCreated), &event); err != nil || event.Goal == nil {
		t.Fatal("goal not created", err)
	}
	return *event.Goal
}

func TestFrozenHTTPLoopRequest(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	req := scopedRequest(workspace, "loop")
	req.Loop = core.LoopRequest{Version: 1, Reads: 4}
	f.call(t, f.operator, "POST", "/v1/runs", req, http.StatusBadRequest)
	spec := clientGoalSpec(t, f, workspace, "loop-goal")
	spec.Template.Loop = req.Loop
	f.call(t, f.operator, "POST", "/v1/goals", spec, http.StatusBadRequest)
	head := waitCapabilityRun(t, f.engine, f.submit(t, f.operator, scopedRequest(workspace, "head")).ID)
	req.SessionID = head.SessionID
	add := core.QueueChange{QueueKey: core.QueueKey{Workspace: workspace, SessionID: head.SessionID},
		RequestID: "enqueue", Action: "add", AfterRunID: head.ID, Request: &req}
	f.call(t, f.operator, "POST", "/v1/queues", add, http.StatusBadRequest)
}

func TestRunsGoalsAndFollowUpsRecordTheCallingClient(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.RunClientFeature) || !slices.Contains(runtime.Features, server.ClientLimitsFeature) {
		t.Fatal("client features missing", err)
	}
	workspace := canonicalTestWorkspace(t)
	agent := registerAgent(t, f, "agent", workspace, control.Limits{}, "read", "submit", "control")
	own := f.submit(t, agent.Token, scopedRequest(workspace, "own"))
	if own.Request.ClientID != agent.Client.ID {
		t.Fatalf("run recorded client %q, want %q", own.Request.ClientID, agent.Client.ID)
	}
	if retry := f.submit(t, agent.Token, scopedRequest(workspace, "own")); retry.ID != own.ID {
		t.Fatalf("a retry was admitted again: %s, was %s", retry.ID, own.ID)
	}
	named := scopedRequest(workspace, "named")
	named.ClientID = agent.Client.ID
	if run := f.submit(t, agent.Token, named); run.Request.ClientID != agent.Client.ID {
		t.Fatalf("own client_id was not kept: %q", run.Request.ClientID)
	}
	spoofed := scopedRequest(workspace, "spoofed")
	spoofed.ClientID = "client_00000000000000000000000000000000"
	f.call(t, agent.Token, "POST", "/v1/runs", spoofed, 400)
	f.call(t, f.operator, "POST", "/v1/runs", spoofed, 400)
	if run := f.submit(t, f.operator, scopedRequest(workspace, "operator")); run.Request.ClientID != "" {
		t.Fatalf("operator run recorded client %q", run.Request.ClientID)
	}

	spec := clientGoalSpec(t, f, workspace, "goal")
	if goal := createClientGoal(t, f, agent.Token, spec); goal.Spec.Template.ClientID != agent.Client.ID {
		t.Fatalf("goal template recorded client %q", goal.Spec.Template.ClientID)
	}
	spoofedGoal := clientGoalSpec(t, f, workspace, "spoofed-goal")
	spoofedGoal.Template.ClientID = spoofed.ClientID
	f.call(t, agent.Token, "POST", "/v1/goals", spoofedGoal, 400)

	ended := waitCapabilityRun(t, f.engine, own.ID)
	next := scopedRequest(workspace, "next")
	next.SessionID = ended.SessionID
	add := core.QueueChange{QueueKey: core.QueueKey{Workspace: workspace, SessionID: ended.SessionID},
		RequestID: "add", Action: "add", AfterRunID: ended.ID, Request: &next}
	var event core.QueueEvent
	if err := json.Unmarshal(f.call(t, agent.Token, "POST", "/v1/queues", add, 201), &event); err != nil ||
		event.Change == nil || event.Change.Request == nil || event.Change.Request.ClientID != agent.Client.ID {
		t.Fatalf("follow-up recorded %+v: %v", event.Change, err)
	}
	stolen := next
	stolen.RequestID, stolen.ClientID = "stolen", spoofed.ClientID
	add.RequestID, add.Request, add.ExpectedRevision = "stolen", &stolen, event.Revision
	f.call(t, agent.Token, "POST", "/v1/queues", add, 400)
}

func TestClientLimitsRefuseWithTheirCodesAndSpareTheOperator(t *testing.T) {
	hold := make(chan struct{})
	f := newCapabilityFixture(t, &capabilityBackend{hold: hold})
	t.Cleanup(func() { close(hold) })
	refusal := func(t *testing.T, data []byte, code string) string {
		t.Helper()
		var body struct{ Error, Code string }
		if err := json.Unmarshal(data, &body); err != nil || body.Code != code {
			t.Fatalf("refusal %s, want code %s: %v", data, code, err)
		}
		return body.Error
	}

	workspace := canonicalTestWorkspace(t)
	limited := registerAgent(t, f, "limited", workspace, control.Limits{MaxActiveRuns: 1}, "read", "submit")
	first := f.submit(t, limited.Token, scopedRequest(workspace, "first"))
	refusal(t, f.call(t, limited.Token, "POST", "/v1/runs", scopedRequest(workspace, "second"), 429), "client_run_limit")
	if retry := f.submit(t, limited.Token, scopedRequest(workspace, "first")); retry.ID != first.ID {
		t.Fatalf("a retry at the limit answered %s, was %s", retry.ID, first.ID)
	}
	f.submit(t, f.operator, scopedRequest(workspace, "operator-1"))

	floorWorkspace := canonicalTestWorkspace(t)
	floored := registerAgent(t, f, "floored", floorWorkspace, control.Limits{StopAtLeftPercent: 20},
		"read", "submit", "billing.api-key")
	reset := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if err := f.engine.Quota.Record(quota.Status{Provider: string(provider.OpenAI), Auth: string(provider.OAuth),
		Windows:    []quota.Window{{Name: "weekly", UsedPercent: 50}, {Name: "five_hour", UsedPercent: 90, ResetAt: &reset}},
		ObservedAt: time.Now().UTC(), Source: "query"}); err != nil {
		t.Fatal(err)
	}
	message := refusal(t, f.call(t, floored.Token, "POST", "/v1/runs", scopedRequest(floorWorkspace, "low"), 429), "client_quota_floor")
	if !strings.Contains(message, `"five_hour"`) || !strings.Contains(message, reset.Format(time.RFC3339)) {
		t.Fatalf("refusal does not name the window and its reset: %s", message)
	}
	refusal(t, f.call(t, floored.Token, "POST", "/v1/goals", clientGoalSpec(t, f, floorWorkspace, "low-goal"), 429), "client_quota_floor")
	paid := scopedRequest(floorWorkspace, "paid")
	paid.Auth = provider.APIKey
	f.submit(t, floored.Token, paid)
	f.submit(t, f.operator, scopedRequest(floorWorkspace, "operator-2"))

	familyWindow := func(name string) {
		t.Helper()
		if err := f.engine.Quota.Record(quota.Status{Provider: string(provider.OpenAI), Auth: string(provider.OAuth),
			Windows:    []quota.Window{{Name: "seven_day", UsedPercent: 50}, {Name: name, UsedPercent: 95}},
			ObservedAt: time.Now().UTC(), Source: "query"}); err != nil {
			t.Fatal(err)
		}
	}
	familyWindow("seven_day_other")
	f.submit(t, floored.Token, scopedRequest(floorWorkspace, "other-family"))
	familyWindow("seven_day_fixture")
	message = refusal(t, f.call(t, floored.Token, "POST", "/v1/runs", scopedRequest(floorWorkspace, "own-family"), 429), "client_quota_floor")
	if !strings.Contains(message, `"seven_day_fixture"`) {
		t.Fatalf("refusal does not name the family window: %s", message)
	}
}

func TestClientQuitLeavesAnotherClientsSessionAndGoalRunning(t *testing.T) {
	hold := make(chan struct{})
	f := newCapabilityFixture(t, &capabilityBackend{hold: hold})
	t.Cleanup(func() { close(hold) })
	workspace := canonicalTestWorkspace(t)
	a := registerAgent(t, f, "a", workspace, control.Limits{}, "read", "submit", "control")
	b := registerAgent(t, f, "b", workspace, control.Limits{}, "read", "submit", "control")
	runA := f.submit(t, a.Token, scopedRequest(workspace, "run-a"))
	runB := f.submit(t, b.Token, scopedRequest(workspace, "run-b"))
	resume := func(goal core.Goal) {
		t.Helper()
		f.call(t, f.operator, "POST", "/v1/goals/"+goal.ID+"/controls", core.GoalChange{RequestID: "resume-" + goal.ID,
			ExpectedControl: goal.ControlRevision, Action: "resume"}, 201)
	}
	goalA := createClientGoal(t, f, a.Token, clientGoalSpec(t, f, workspace, "goal-a"))
	goalB := createClientGoal(t, f, b.Token, clientGoalSpec(t, f, workspace, "goal-b"))
	resume(goalA)
	resume(goalB)

	quit := core.Quit{RequestID: "quit", Workspace: workspace}
	data := f.call(t, a.Token, "POST", "/v1/workspaces/quit", quit, 200)
	var receipt core.QuitReceipt
	if err := json.Unmarshal(data, &receipt); err != nil || receipt.ClientID != a.Client.ID ||
		len(receipt.Sessions) != 1 || receipt.Sessions[0].RunID != runA.ID || !receipt.Sessions[0].Stopped ||
		!slices.Equal(receipt.PausedGoals, []string{goalA.ID}) {
		t.Fatalf("client quit answered %s: %v", data, err)
	}
	if final := waitCapabilityRun(t, f.engine, runA.ID); final.State != core.Cancelled {
		t.Fatalf("the quitting client's run ended %s", final.State)
	}
	if run, _, _, err := f.engine.Snapshot(runB.ID, 0); err != nil || run.State != core.Running {
		t.Fatalf("another client's run is %s: %v", run.State, err)
	}
	if goal, err := f.engine.Goal(t.Context(), goalB.ID); err != nil || goal.State != core.GoalActive {
		t.Fatalf("another client's goal is %s: %v", goal.State, err)
	}
	if again := f.call(t, a.Token, "POST", "/v1/workspaces/quit", quit, 200); !bytes.Equal(again, data) {
		t.Fatalf("a retry answered\n%s\ninstead of\n%s", again, data)
	}

	var other core.QuitReceipt
	if err := json.Unmarshal(f.call(t, b.Token, "POST", "/v1/workspaces/quit", quit, 200), &other); err != nil ||
		other.ClientID != b.Client.ID || len(other.Sessions) != 1 || other.Sessions[0].RunID != runB.ID ||
		!slices.Equal(other.PausedGoals, []string{goalB.ID}) {
		t.Fatalf("the other client's quit with the same request ID answered %+v: %v", other, err)
	}
}
