package client

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const goalGraphFixture = `{"id":"G1","parent_run_id":"L1","root_run_id":"L1","request":{"request_id":"G1","nodes":[` +
	`{"task":{"request_id":"look","prompt":"find","role":"engine","model_slot":"light","batch":1,"mode":"plan",` +
	`"allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":4,"max_tokens":0,"timeout_seconds":600}}]},` +
	`"nodes":[{"id":"look","task_request_id":"graph:G1:look","run_id":"R1","state":"waiting","reason":"plan limit",` +
	`"plan_wait":{"slot":"light","stop_at_percent":5,"routes":[]},"native":true}],"state":"waiting"}`

func TestGraphsReadALeadsBatches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/L1/graphs":
			_, _ = io.WriteString(w, "["+goalGraphFixture+"]")
		case "/v1/runs/L1/graphs/G1":
			_, _ = io.WriteString(w, goalGraphFixture)
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	}))
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	defer transport.CloseIdleConnections()
	c := &Client{http: &http.Client{Transport: transport}}

	list, listErr := c.Graphs(t.Context(), "L1")
	one, oneErr := c.Graph(t.Context(), "L1", "G1")
	if listErr != nil || oneErr != nil || len(list) != 1 {
		t.Fatalf("graph reads: %v %v %d", listErr, oneErr, len(list))
	}
	for _, view := range []protocol.GraphView{list[0], one} {
		task := view.Nodes[0]
		if task.Batch != 1 || task.Role != "engine" || task.ModelSlot != "light" || task.State != "waiting" ||
			task.Reason != "plan limit" || task.PlanWait == nil || task.PlanWait.Slot != "light" {
			t.Fatalf("task view: %+v", task)
		}
		if data, err := view.MarshalJSON(); err != nil || string(data) != goalGraphFixture {
			t.Fatalf("original JSON not kept: %s %v", data, err)
		}
	}
}

func TestALeadIssuesBatchesInEveryTurn(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	request, _ := f.leadTurn(first)
	if !strings.Contains(request.Instructions, "one Batch: a single task_graph call") {
		t.Fatalf("the first turn issues no Batch: %q", request.Instructions)
	}
	f.submit(first, leadEnd(`{"status":"continue"}`), false)
	if request, _ = f.leadTurn(f.expect("submit")); !strings.Contains(request.Instructions, "one Batch: a single task_graph call") {
		t.Fatalf("the next turn issues no Batch: %q", request.Instructions)
	}
}

func relayUndecidableFixture(t *testing.T) (*goalFixture, protocol.GoalDecision, string) {
	t.Helper()
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	return f, first, f.leadChild(time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC), protocol.Completed)
}

func checkOperation(t *testing.T, d protocol.GoalDecision) (protocol.GoalCheckOperation, protocol.GoalCheckpoint) {
	t.Helper()
	var operation protocol.GoalCheckOperation
	var checkpoint protocol.GoalCheckpoint
	if d.Kind != "check" || json.Unmarshal(d.Payload, &operation) != nil || json.Unmarshal(d.Checkpoint, &checkpoint) != nil {
		t.Fatalf("not a check: %s %s %s", d.Kind, d.Payload, d.Checkpoint)
	}
	return operation, checkpoint
}

func TestAnUndecidableCheckRunsAgainThenHolds(t *testing.T) {
	f, first, build := relayUndecidableFixture(t)
	if request, _ := f.leadTurn(first); !strings.Contains(request.Instructions, "a write_scope, its Scope") {
		t.Fatalf("the lead did not get Scopes: %q", request.Instructions)
	}
	f.submit(first, leadEnd(`{"status":"check","step":"verify"}`), false, build)
	batch := f.expect("check")
	f.checked(batch, 0, "PASS")
	f.goal.LastResult.Outcome = protocol.GoalOutcomeUndecidable
	again := f.expect("check")
	if operation, checkpoint := checkOperation(t, again); operation.RunID != build || checkpoint.Stage != "batch-checking" ||
		checkpoint.CheckReruns != 1 || !strings.Contains(checkpoint.CheckNote, "(1 of 2)") || len(operation.Checks) != 1 {
		t.Fatalf("an undecidable batch check was not run again: %+v %+v", operation, checkpoint)
	}
	f.checked(again, 0, "PASS")
	reading := f.expect("submit")
	if request, checkpoint := f.leadTurn(reading); !strings.Contains(request.Prompt, "step verify and all passed") ||
		checkpoint.CheckReruns != 0 || checkpoint.CheckNote != "" {
		t.Fatalf("the judged batch check did not reach the lead: %q %+v", request.Prompt, checkpoint)
	}

	f.submit(reading, leadEnd(`{"status":"done"}`), false)
	check := f.expect("check")
	for round := 1; round <= 2; round++ {
		f.checked(check, 0, "PASS")
		f.goal.LastResult.Outcome = protocol.GoalOutcomeUndecidable
		check = f.expect("check")
		if operation, checkpoint := checkOperation(t, check); operation.RunID != build || checkpoint.Stage != "checking" ||
			checkpoint.CheckReruns != round {
			t.Fatalf("rerun %d: %+v %+v", round, operation, checkpoint)
		}
	}
	f.checked(check, 0, "PASS")
	f.goal.LastResult.Outcome = protocol.GoalOutcomeUndecidable
	hold := f.expect("hold")
	var held protocol.GoalHoldOperation
	if err := json.Unmarshal(hold.Payload, &held); err != nil ||
		held.Reason != "the checks could not be judged: the files changed while they ran, also after running them again 2 times" {
		t.Fatalf("the hold is not in plain words: %+v %v", held, err)
	}
	f.result(hold, "operation-hold", map[string]any{})
	resumed := f.expect("check")
	if _, checkpoint := checkOperation(t, resumed); checkpoint.CheckReruns != 1 {
		t.Fatalf("resuming did not start a new round: %+v", checkpoint)
	}
	f.checked(resumed, 0, "PASS")
	var checkpoint protocol.GoalCheckpoint
	if review := f.expect("review"); json.Unmarshal(review.Checkpoint, &checkpoint) != nil ||
		checkpoint.CheckReruns != 0 || checkpoint.CheckNote != "" {
		t.Fatalf("a judged check kept the rerun note: %+v", checkpoint)
	}
}

var goalFoldedFlags = []string{"graphs", "write_scopes", "memory_gates", "detour_restated", "repair_consult", "agreement_recall"}

func TestARelayCheckpointRecordsNoEngineFeatures(t *testing.T) {
	for _, tasks := range []int{0, 16} {
		f := newGoalFixture(t, true)
		f.goal.Spec.Template.MaxTasks = tasks
		f.goal.Spec.Template.MemoryScope = "all"
		f.goal.Spec.Template.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
		f.goal.Spec.ModelSlots = []string{"plan", "work", "consult"}
		f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
		f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
		var checkpoint map[string]json.RawMessage
		if err := json.Unmarshal(f.expect("submit").Checkpoint, &checkpoint); err != nil {
			t.Fatal(err)
		}
		for _, key := range goalFoldedFlags {
			if _, ok := checkpoint[key]; ok {
				t.Fatalf("with max tasks %d the checkpoint recorded %s: %s", tasks, key, goalRaw(checkpoint))
			}
		}
	}
}

func TestACheckpointWithEarlierFeatureRecordsStillReads(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(f.goal.Checkpoint, &stored); err != nil {
		t.Fatal(err)
	}
	for _, key := range goalFoldedFlags[:5] {
		stored[key] = json.RawMessage("true")
	}
	stored["agreement_recall"] = json.RawMessage(`"earlier restatement"`)
	f.goal.Checkpoint = goalRaw(stored)
	request, _ := f.leadTurn(f.expect("submit"))
	if strings.Contains(request.Prompt, "earlier restatement") {
		t.Fatalf("the lead turn carries the earlier restatement: %q", request.Prompt)
	}
}
