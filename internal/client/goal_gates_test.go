package client

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func gatePoint(t *testing.T, d protocol.GoalDecision) string {
	t.Helper()
	if d.Kind != "submit" {
		if strings.Contains(string(d.Payload), "memory_gate") {
			t.Fatalf("a %s operation carries memory_gate: %s", d.Kind, d.Payload)
		}
		return ""
	}
	var request protocol.Request
	if err := json.Unmarshal(d.Payload, &request); err != nil {
		t.Fatal(err)
	}
	if request.MemoryGate == nil {
		if strings.Contains(string(d.Payload), "memory_gate") {
			t.Fatalf("an absent memory_gate was sent anyway: %s", d.Payload)
		}
		return ""
	}
	return request.MemoryGate.Point
}

func gateRelay(t *testing.T, scope string, template *protocol.RunMemoryGate, batch string) ([]string, int) {
	t.Helper()
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.Template.MemoryScope = scope
	f.goal.Spec.Template.MemoryGate = template
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{
		"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"},
		"work": {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
	}
	f.outputs, f.graphs = map[string]string{}, map[string][]map[string]any{}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	var points []string
	next := func(kind string) protocol.GoalDecision {
		t.Helper()
		d := f.expect(kind)
		points = append(points, gatePoint(t, d))
		return d
	}
	first := next("submit")
	f.leadTurn(first)
	a := f.buildChild(time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC), protocol.Completed, f.onSlot(f.goal.Spec.Template, "work"))
	lead := f.submit(first, leadEnd(`{"status":"check","step":"verify"}`), false, a)
	view := f.batchView(lead, "G1", a)
	view["state"] = batch
	for _, node := range view["nodes"].([]any) {
		node.(map[string]any)["state"] = batch
	}
	f.graphs[lead] = []map[string]any{view}
	f.checked(next("check"), 0, "PASS")
	back := next("submit")
	f.leadTurn(back)
	f.submit(back, leadEnd(`{"status":"continue"}`), false)
	plain := next("submit")
	f.leadTurn(plain)
	f.submit(plain, leadEnd(`{"status":"done"}`), false)
	f.checked(next("check"), 1, "FAIL")
	repair := next("submit")
	if f.leadTurn(repair); !repair.Repair {
		t.Fatalf("the failed check did not go back to the lead as a repair: %+v", repair)
	}
	f.submit(repair, leadEnd(`{"status":"done"}`), false)
	checkID := f.checked(next("check"), 0, "PASS")
	read := 0
	for _, p := range f.paths {
		if strings.HasSuffix(p, "/graphs") {
			read++
		}
	}
	reviewing := next("review")
	var review protocol.GoalReviewOperation
	if err := json.Unmarshal(reviewing.Payload, &review); err != nil || review.RunID != a {
		t.Fatalf("the review is not of the Work child: %+v %v", review, err)
	}
	receipt := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(a, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": review.Checks[0], "binding": "same_observed_state", "receipt": receipt}}}})
	f.result(reviewing, "operation-review", ref)
	if _, err := comparisonBundleRequest(next("submit")); err != nil {
		t.Fatal(err)
	}
	return points, read
}

func comparisonBundleRequest(d protocol.GoalDecision) (protocol.Request, error) {
	var request protocol.Request
	if err := json.Unmarshal(d.Payload, &request); err != nil || request.ReviewReference == nil || request.Mode != "plan" {
		return request, errors.New("not a closing comparison: " + string(d.Payload))
	}
	return request, nil
}

var gateRelaySteps = []string{"first lead turn", "batch check", "turn after the Batch", "plain turn",
	"final check", "repair turn", "recheck", "review", "closing comparison"}

func TestARelayNamesEachMemoryGatePointAtItsMoment(t *testing.T) {
	agreed := &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	ended := []string{protocol.GatePlanAgreement, "", protocol.GateDetourReturn, "", "", protocol.GateScopeCheck, "", "", protocol.GateIntentComparison}
	running := slices.Clone(ended)
	running[2] = ""
	other := slices.Clone(ended)
	other[0] = ""
	for name, c := range map[string]struct {
		template *protocol.RunMemoryGate
		batch    string
		want     []string
	}{
		"completed Batch":      {agreed, "completed", ended},
		"failed Batch":         {agreed, "failed", ended},
		"cancelled Batch":      {agreed, "cancelled", ended},
		"running Batch":        {agreed, "running", running},
		"template with a gate": {&protocol.RunMemoryGate{Point: protocol.GateDetourReturn}, "completed", other},
	} {
		t.Run(name, func(t *testing.T) {
			points, read := gateRelay(t, "workspace", c.template, c.batch)
			for i, step := range gateRelaySteps {
				if points[i] != c.want[i] {
					t.Errorf("%s named %q, want %q", step, points[i], c.want[i])
				}
			}
			if read == 0 {
				t.Error("the policy did not read the lead turn's Batches")
			}
		})
	}
}

func TestARelayWithoutMemoryNamesNoGatePoint(t *testing.T) {
	_, gated := gateRelay(t, "workspace", &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}, "completed")
	points, read := gateRelay(t, "", nil, "completed")
	for i, step := range gateRelaySteps {
		if points[i] != "" {
			t.Errorf("%s named %q", step, points[i])
		}
	}
	if read >= gated {
		t.Errorf("the policy read Batches %d times, as often as a relay that names the points (%d)", read, gated)
	}
}

func TestAnInterruptedLeadTurnsBatchStillMarksTheDetourReturn(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.Template.MemoryScope = "all"
	f.goal.Spec.Template.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
	f.graphs = map[string][]map[string]any{}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	a := f.leadChild(time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC), protocol.Completed)
	f.graphs["run-cut"] = []map[string]any{f.batchView("run-cut", "G1", a)}
	for sequence := range uint64(3) {
		f.events["run-cut"] = append(f.events["run-cut"], map[string]any{"run_id": "run-cut", "sequence": sequence + 1,
			"kind": "message", "message": map[string]any{"role": "assistant", "content": "working"}})
	}
	f.result(first, "operation-cut", map[string]any{"run_id": "run-cut", "sequence": 3, "state": protocol.Interrupted})
	f.goal.LastResult.Outcome = string(protocol.Interrupted)
	cut := f.expect("submit")
	f.leadTurn(cut)
	if point := gatePoint(t, cut); point != protocol.GateDetourReturn {
		t.Fatalf("the turn after an interrupted turn's Batch named %q", point)
	}
}

func detourMark(t *testing.T, state string, restated ...string) string {
	t.Helper()
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.Template.MemoryScope = "workspace"
	f.goal.Spec.Template.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{
		"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"},
		"work": {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
	}
	f.outputs, f.graphs = map[string]string{}, map[string][]map[string]any{}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	a := f.buildChild(time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC), protocol.Completed, f.onSlot(f.goal.Spec.Template, "work"))
	f.restated = restated
	lead := f.submit(first, leadEnd(`{"status":"continue"}`), false, a)
	view := f.batchView(lead, "G1", a)
	view["state"] = state
	for _, node := range view["nodes"].([]any) {
		node.(map[string]any)["state"] = state
	}
	f.graphs[lead] = []map[string]any{view}
	back := f.expect("submit")
	f.leadTurn(back)
	return gatePoint(t, back)
}

func TestADetourReturnIsMarkedOnlyWhereTheEngineDidNotRestateIt(t *testing.T) {
	for name, c := range map[string]struct {
		state    string
		restated []string
		want     string
	}{
		"restated ended Batch":         {"completed", []string{"G1"}, ""},
		"unrestated ended Batch":       {"cancelled", nil, protocol.GateDetourReturn},
		"another graph restated":       {"failed", []string{"G0"}, protocol.GateDetourReturn},
		"unrestated interrupted Batch": {"interrupted", nil, protocol.GateDetourReturn},
		"running Batch":                {"running", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if point := detourMark(t, c.state, c.restated...); point != c.want {
				t.Errorf("the lead turn after a %s Batch named %q, want %q", c.state, point, c.want)
			}
		})
	}
}

func TestStartRelayRefusesATemplateWithAMemoryGate(t *testing.T) {
	f := newGoalFixture(t, true)
	template := f.goal.Spec.Template
	template.MemoryScope, template.MemoryGate = "workspace", &protocol.RunMemoryGate{Point: protocol.GateScopeCheck}
	_, err := f.client.StartRelay(t.Context(), RelaySpec{Template: template, PlanRunID: "run-1",
		Original: protocol.IntentInput{Text: "Add a flag"}, PolicySHA: strings.Repeat("a", 64), Limits: RelayLimits(time.Now())})
	if !errors.Is(err, protocol.ErrInvalid) || len(f.paths) != 0 {
		t.Fatalf("a template with memory_gate was not refused before any call: %v %v", err, f.paths)
	}
}

func TestAGoalStartedFromAnIntentNamesNoGatePoint(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MemoryScope = "all"
	if point := gatePoint(t, f.reviewed()); point != "" {
		t.Fatalf("the closing comparison named %q", point)
	}
}
