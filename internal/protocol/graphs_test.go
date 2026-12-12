package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func leadSlotsFor(light bool) []string {
	if light {
		return []string{"plan", "work", "light"}
	}
	return []string{"plan", "work"}
}

func TestLeadInstructionsIssueBatches(t *testing.T) {
	for _, light := range []bool{false, true} {
		batch := LeadInstructions(leadSlotsFor(light))
		lookup := `model_slot "plan"`
		if light {
			lookup = `model_slot "light"`
		}
		for _, want := range []string{"one Batch: a single task_graph call", "task_graph_status", "task_wait",
			`mode work, model_slot "work"`, "mode plan, " + lookup, "Independent read-only TASKs run at the same time", "shared names and formats",
			"ASSESS the results against the intent before the next Batch", "accomplished only with evidence",
			"PHASE n", "PHASE 1 committed", "ADP 3-0 (21 March 2025), para 4-18", "continue_run_id", RelayLeadFence} {
			if !strings.Contains(batch, want) {
				t.Fatalf("the lead (light %v) lacks %q: %q", light, want, batch)
			}
		}
		words := strings.ToLower(strings.NewReplacer("task_graph_status", "", "task_graph", "").Replace(batch))
		for _, banned := range []string{"graph", "dag", "node"} {
			if strings.Contains(words, banned) {
				t.Fatalf("lead instructions (light %v) say %q outside the tool names: %q", light, banned, batch)
			}
		}
	}
}

const goalGraphView = `{"id":"G1","parent_run_id":"L1","root_run_id":"L1","future":{"n":9007199254740993},` +
	`"request":{"request_id":"G1","nodes":[` +
	`{"task":{"request_id":"look","prompt":"find the flag","role":"engine","context":"intent","instructions":"report",` +
	`"model_slot":"light","batch":2,"mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,` +
	`"max_turns":4,"max_tokens":0,"timeout_seconds":600,"native":{"keep":true}}},` +
	`{"task":{"request_id":"build","prompt":"build it","role":"screen","model_slot":"work","batch":2,"mode":"work",` +
	`"allow_write":true,"allow_exec":true,"allow_delegate":false,"max_turns":20,"max_tokens":0,"timeout_seconds":900},` +
	`"after":["look"]}]},` +
	`"nodes":[{"id":"look","task_request_id":"graph:G1:look","run_id":"R1","state":"completed","sequence":7},` +
	`{"id":"build","after":["look"],"task_request_id":"graph:G1:build","run_id":"R2","state":"waiting",` +
	`"reason":"plan limit","plan_wait":{"slot":"work","stop_at_percent":5,"reset_at":"2026-11-18T12:00:00Z",` +
	`"routes":[{"role":"primary","provider":"anthropic","auth":"oauth","model":"m","left_percent":3}],"extra":1},"later":"x"}],` +
	`"state":"running"}`

func TestGoalGraphViewKeepsPlanWaitAndUnknownFields(t *testing.T) {
	var view GraphView
	if err := json.Unmarshal([]byte(goalGraphView), &view); err != nil {
		t.Fatal(err)
	}
	look, build := view.Nodes[0], view.Nodes[1]
	if look.Batch != 2 || look.Role != "engine" || look.ModelSlot != "light" || look.PlanWait != nil ||
		build.Batch != 2 || build.Role != "screen" || build.ModelSlot != "work" || build.PlanWait == nil ||
		build.PlanWait.Slot != "work" || build.PlanWait.StopAt != 5 || build.PlanWait.ResetAt == nil ||
		len(build.PlanWait.Routes) != 1 || *build.PlanWait.Routes[0].LeftPercent != 3 ||
		view.Request.Nodes[0].Task.Context != "intent" || view.Request.Nodes[0].Task.Instructions != "report" {
		t.Fatalf("goal graph view lost fields: %+v", view)
	}
	data, err := json.Marshal(view)
	if err != nil || string(data) != goalGraphView {
		t.Fatalf("graph view did not keep its original JSON: %s %v", data, err)
	}
	for name, broken := range map[string]string{
		"plan_wait on a running task": strings.Replace(goalGraphView, `"state":"waiting"`, `"state":"running"`, 1),
		"plan_wait without a slot":    strings.Replace(goalGraphView, `"slot":"work"`, `"slot":""`, 1),
		"invalid slot name":           strings.Replace(goalGraphView, `"model_slot":"light"`, `"model_slot":"Light!"`, 1),
		"negative batch":              strings.Replace(goalGraphView, `"batch":2,"mode":"plan"`, `"batch":-1,"mode":"plan"`, 1),
	} {
		if err := json.Unmarshal([]byte(broken), &GraphView{}); !errors.Is(err, ErrProtocol) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestLeadInstructionsSayWhenToGoOnWithAWorker(t *testing.T) {
	batch := LeadInstructions([]string{"plan", "work", "review"})
	for _, want := range []string{"When the turn names the relay's workers", "continue_run_id, its model_slot and the batch",
		"unless its line says to start fresh", "brief it from that run's report", "never continue a review or checking TASK"} {
		if !strings.Contains(batch, want) {
			t.Fatalf("the lead lacks %q: %q", want, batch)
		}
	}
	if RelayWorkersHeader == "" || !strings.HasSuffix(RelayWorkersHeader, "\n") {
		t.Fatalf("the workers header %q does not open its own lines", RelayWorkersHeader)
	}
}
