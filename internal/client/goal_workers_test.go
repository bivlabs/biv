package client

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

type workerNode struct {
	run, role, slot, mode string
	batch                 int
}

func (f *goalFixture) workersView(lead, id string, nodes ...workerNode) map[string]any {
	var specs, views []any
	for i, n := range nodes {
		task := "task-" + string(rune('a'+i))
		specs = append(specs, map[string]any{"task": map[string]any{"request_id": task, "prompt": "Work on " + n.role,
			"role": n.role, "model_slot": n.slot, "batch": n.batch, "mode": n.mode, "allow_write": n.mode == "work",
			"allow_exec": false, "allow_delegate": false, "max_turns": 10, "max_tokens": 0, "timeout_seconds": 900}})
		views = append(views, map[string]any{"id": task, "task_request_id": "graph:" + id + ":" + task,
			"run_id": n.run, "state": "completed", "sequence": f.runs[n.run]["sequence"]})
	}
	return map[string]any{"id": id, "parent_run_id": lead, "root_run_id": lead, "state": "completed",
		"request": map[string]any{"request_id": "batch-" + id, "nodes": specs}, "nodes": views}
}

func conversation(tokens int) map[string]any {
	return map[string]any{"usage": map[string]any{"known": true, "normalized": map[string]any{"total_input_tokens": tokens}}}
}

func leadPrompt(t *testing.T, d protocol.GoalDecision) string {
	t.Helper()
	var request protocol.Request
	if d.Kind != "submit" || json.Unmarshal(d.Payload, &request) != nil {
		t.Fatalf("not a lead turn: %+v", d)
	}
	return request.Prompt
}

func workersRelay(t *testing.T, sizes map[string]int, nodes func(f *goalFixture, runs []string) []workerNode) (*goalFixture, string, []string) {
	t.Helper()
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.Template.SessionID = "relay-session"
	f.goal.Spec.ModelSlots = []string{"plan", "work", "review"}
	f.slots = map[string]protocol.Request{
		"plan":   {Provider: "anthropic", Auth: "oauth", Model: "lead"},
		"work":   {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
		"review": {Provider: "anthropic", Auth: "oauth", Model: "reviewer"},
	}
	f.outputs, f.graphs = map[string]string{}, map[string][]map[string]any{}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	if strings.Contains(leadPrompt(t, first), protocol.RelayWorkersHeader) {
		t.Fatal("the first lead turn lists workers before any Batch")
	}
	f.leadTurn(first)
	at := time.Date(2026, 11, 21, 7, 0, 0, 0, time.UTC)
	var runs []string
	for i, role := range []string{"screen", "docs", "review", "screen"} {
		run := f.buildChild(at.Add(time.Duration(i)*time.Second), protocol.Completed, f.onSlot(f.goal.Spec.Template, "work"))
		if tokens := sizes[role+string(rune('0'+i))]; tokens > 0 {
			f.append(run, "usage", conversation(tokens/3))
			f.append(run, "usage", conversation(tokens))
		}
		runs = append(runs, run)
	}
	lead := f.submit(first, leadEnd(`{"status":"continue"}`), false, runs...)
	f.runs[lead]["session_id"] = f.goal.Spec.Template.SessionID
	f.graphs[lead] = []map[string]any{f.workersView(lead, "G1", nodes(f, runs)...)}
	return f, leadPrompt(t, f.expect("submit")), runs
}

func TestALeadTurnNamesTheRelaysWorkersAndWhichToGoOnWith(t *testing.T) {
	sizes := map[string]int{"screen0": 21000, "docs1": 150000, "review2": 9000, "screen3": 30000}
	_, prompt, runs := workersRelay(t, sizes, func(f *goalFixture, runs []string) []workerNode {
		return []workerNode{{runs[0], "screen", "frontend", "work", 1}, {runs[1], "docs", "documents", "work", 1},
			{runs[2], "review", "review", "plan", 1}, {runs[3], "screen", "frontend", "work", 2}}
	})
	for _, want := range []string{protocol.RelayWorkersHeader,
		"- screen · work · model_slot frontend · batch 2 · run " + runs[3] + " · completed · conversation about 30000 tokens · go on with it",
		"- docs · work · model_slot documents · batch 1 · run " + runs[1] + " · completed · conversation about 150000 tokens · start fresh: its conversation passed 100000 tokens",
		"- review · plan · model_slot review · batch 1 · run " + runs[2] + " · completed · conversation about 9000 tokens · start fresh: a review or a check looks again",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the lead turn lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, runs[0]) {
		t.Fatalf("an area names its earlier run, not its latest:\n%s", prompt)
	}
}

func TestALeadTurnGoesOutWhenItsWorkersCannotBeRead(t *testing.T) {
	_, prompt, _ := workersRelay(t, nil, func(f *goalFixture, runs []string) []workerNode {
		return []workerNode{{runs[0], "screen", "frontend", "work", 1}, {"RMISSINGRUNAAAAAAAAAAAAAAAAA", "docs", "documents", "work", 1}}
	})
	if !strings.Contains(prompt, protocol.RelayWorkersHeader+"(not readable this turn; go by the TASK reports you have)") ||
		!strings.Contains(prompt, "Go on leading the agreed work to its end.") {
		t.Fatalf("an unreadable list held or emptied the turn:\n%s", prompt)
	}
}

func TestTheClosingComparisonGetsNoWorkersList(t *testing.T) {
	_, d, _, _, _ := batchComparison(t, true)
	request, _ := comparisonBundle(t, d)
	if strings.Contains(request.Prompt, protocol.RelayWorkersHeader) {
		t.Fatalf("the closing comparison got the lead's workers list:\n%s", request.Prompt)
	}
}
