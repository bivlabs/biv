package client

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const splitIntent = `{"version":1,"original":{"text":"Create a/one.txt and b/two.txt with one Work TASK per folder, at the same time"},"caller":{"kind":"agent","id":"fixture"},` +
	`"definition":{"objective":"Write two files","scope":["a","b"],"exclusions":[],"constraints":[],"criteria":[` +
	`{"id":"c1","text":"Both files hold their line"},{"id":"c2","text":"One Work TASK per folder wrote it, and the two ran at the same time"}]}}`

func (f *goalFixture) batchView(lead, id string, children ...string) map[string]any {
	var specs, nodes []any
	for i, child := range children {
		folder := string(rune('a' + i))
		task := "build-" + folder
		specs = append(specs, map[string]any{"task": map[string]any{"request_id": task, "prompt": "Write " + folder,
			"role": "files", "model_slot": "work", "batch": 1, "write_scope": []string{folder}, "mode": "work",
			"allow_write": true, "allow_exec": false, "allow_delegate": false, "max_turns": 10, "max_tokens": 0, "timeout_seconds": 900}})
		nodes = append(nodes, map[string]any{"id": task, "task_request_id": "graph:" + id + ":" + task,
			"run_id": child, "state": "completed", "sequence": f.runs[child]["sequence"]})
	}
	return map[string]any{"id": id, "parent_run_id": lead, "root_run_id": lead, "state": "completed",
		"request": map[string]any{"request_id": "batch-1", "nodes": specs}, "nodes": nodes}
}

func batchComparison(t *testing.T, issued bool) (*goalFixture, protocol.GoalDecision, string, string, string) {
	t.Helper()
	f := newGoalFixture(t, true)
	f.latest = goalTestIntent(t, splitIntent, 1)
	f.goal.Intent = f.latest
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{
		"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"},
		"work": {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
	}
	f.outputs, f.graphs = map[string]string{}, map[string][]map[string]any{}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	start := time.Date(2026, 11, 18, 14, 9, 37, 0, time.UTC)
	build := f.onSlot(f.goal.Spec.Template, "work")
	a := f.buildChild(start, protocol.Completed, build)
	b := f.buildChild(start.Add(time.Second), protocol.Completed, build)
	f.outputs[a], f.outputs[b] = "Created only a/one.txt.", "Created only b/two.txt."
	lead := f.submit(first, leadEnd(`{"status":"done"}`), false, a, b)
	if issued {
		f.graphs[lead] = []map[string]any{f.batchView(lead, "G1", a, b)}
	}
	checkID := f.checked(f.expect("check"), 0, "PASS")
	reviewing := f.expect("review")
	var review protocol.GoalReviewOperation
	if err := json.Unmarshal(reviewing.Payload, &review); err != nil || review.RunID != a {
		t.Fatalf("the review is not of the first Work child: %+v %v", review, err)
	}
	receipt := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(a, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": review.Checks[0], "binding": "same_observed_state", "receipt": receipt}}}})
	f.result(reviewing, "operation-review", ref)
	return f, f.expect("submit"), a, b, lead
}

func comparisonBundle(t *testing.T, d protocol.GoalDecision) (protocol.Request, map[string]json.RawMessage) {
	t.Helper()
	var request protocol.Request
	var bundle map[string]json.RawMessage
	if err := json.Unmarshal(d.Payload, &request); err != nil || request.ReviewReference == nil {
		t.Fatalf("not a closing comparison: %s %v", d.Payload, err)
	}
	_, context, _ := strings.Cut(request.Prompt, "\n")
	if err := json.Unmarshal([]byte(context), &bundle); err != nil {
		t.Fatalf("the comparison context is not one JSON bundle: %v", err)
	}
	return request, bundle
}

func TestTheClosingComparisonGetsTheEnginesBatches(t *testing.T) {
	f, comparing, a, b, lead := batchComparison(t, true)
	request, bundle := comparisonBundle(t, comparing)
	if !strings.Contains(request.Instructions, goalBatchesInstruction) {
		t.Fatalf("the comparison was not told what the block is evidence for: %q", request.Instructions)
	}
	var block goalBatchBlock
	if err := json.Unmarshal(bundle[goalBatchesField], &block); err != nil || len(bundle[goalBatchesField]) > goalBatchBudget {
		t.Fatalf("no bounded %s block: %s %v", goalBatchesField, bundle[goalBatchesField], err)
	}
	want := []struct{ run, id, scope, other, start, end, report string }{
		{a, "build-a", "a", "1/build-b", "2026-11-18T14:09:37.000Z", "2026-11-18T14:09:47.000Z", "Created only a/one.txt."},
		{b, "build-b", "b", "1/build-a", "2026-11-18T14:09:38.000Z", "2026-11-18T14:09:48.000Z", "Created only b/two.txt."},
	}
	if block.Source != goalBatchesSource || block.Omitted != "" || len(block.Batches) != 1 || block.Batches[0].Lead != lead ||
		block.Batches[0].Number != 1 || block.Batches[0].ID != "G1" || block.Batches[0].State != "completed" || len(block.Batches[0].Tasks) != len(want) {
		t.Fatalf("the block does not hold the lead's one Batch: %s", bundle[goalBatchesField])
	}
	for i, w := range want {
		task := block.Batches[0].Tasks[i]
		if task.ID != w.id || task.RunID != w.run || task.Mode != "work" || task.ModelSlot != "work" || task.Role != "files" ||
			!slices.Equal(task.Scope, []string{w.scope}) || task.State != "completed" || task.Started != w.start || task.Ended != w.end ||
			task.Overlapped == nil || !slices.Equal(*task.Overlapped, []string{w.other}) || task.Report != w.report {
			t.Fatalf("TASK %d is not the engine's record: %+v", i, task)
		}
	}
	evidence := []protocol.IntentEvidenceRef{{RunID: a, Sequence: 6}}
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
		Subject:         protocol.IntentEvidenceRef{RunID: request.SourceRunID, Sequence: request.SourceSequence},
		ReviewReference: request.ReviewReference}
	for _, id := range []string{"c1", "c2"} {
		report.Criteria = append(report.Criteria, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "Fixture assessment.", Evidence: evidence})
	}
	for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
		report.Quality = append(report.Quality, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "Fixture assessment.", Evidence: evidence})
	}
	f.submit(comparing, protocol.IntentComparisonFence+"\n"+string(goalRaw(report))+"\n```", false)
	var accept protocol.GoalAcceptOperation
	if err := json.Unmarshal(f.expect("accept").Payload, &accept); err != nil || accept.RunID != a {
		t.Fatalf("acceptance is not of the reviewed child: %+v %v", accept, err)
	}
}

func TestAClosingComparisonWithoutBatchesIsUnchanged(t *testing.T) {
	f, comparing, _, _, _ := batchComparison(t, false)
	request, bundle := comparisonBundle(t, comparing)
	var checkpoint protocol.GoalCheckpoint
	if err := json.Unmarshal(comparing.Checkpoint, &checkpoint); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range bundle {
			if !yield(key) {
				return
			}
		}
	})
	if !slices.Equal(keys, []string{"final_report", "intent", "observations", "original_document", "review", "review_reference", "subject", "subject_state"}) ||
		strings.Contains(request.Instructions, goalBatchesField) {
		t.Fatalf("the comparison changed without Batches: %v %q", keys, request.Instructions)
	}
	read := slices.ContainsFunc(f.paths, func(p string) bool { return strings.HasSuffix(p, "/graphs") })
	if !read || len(checkpoint.LeadRuns) != 1 {
		t.Fatalf("the lead's turn was not read for Batches: read %v, lead runs %v", read, checkpoint.LeadRuns)
	}
}

func TestTheBatchBlockStaysWithinItsBudget(t *testing.T) {
	start := time.Date(2026, 11, 18, 14, 9, 37, 0, time.UTC)
	var batches []goalBatch
	for n := 1; n <= 3; n++ {
		batch := goalBatch{Number: n, Lead: strings.Repeat(fmt.Sprint(n), 64), ID: strings.Repeat("f", 64), State: "completed"}
		for i := range 16 {
			batch.Tasks = append(batch.Tasks, goalBatchTask{ID: fmt.Sprintf("build-%d", i), Mode: "work", ModelSlot: "work",
				Scope: []string{fmt.Sprintf("pkg/%d", i)}, State: "completed", RunID: strings.Repeat("r", 64),
				start: start, end: start.Add(time.Minute), report: strings.Repeat("é", 400)})
		}
		batches = append(batches, batch)
	}
	goalBatchOverlaps(batches)
	raw := goalBatchesBlock(batches, "core reads stopped at 48: 1 lead turns unread, run times missing for 0 TASKs", goalBatchBudget)
	var block goalBatchBlock
	if err := json.Unmarshal(raw, &block); err != nil || len(raw) > goalBatchBudget {
		t.Fatalf("the block is not JSON within %d bytes: %d %v", goalBatchBudget, len(raw), err)
	}
	kept, reported := 0, 0
	for i, batch := range block.Batches {
		for j, task := range batch.Tasks {
			if batch.Number != i+1 || task.ID != fmt.Sprintf("build-%d", j) || task.Started == "" || task.Overlapped == nil {
				t.Fatalf("the block did not keep the records in order: %+v", task)
			}
			kept++
			if task.Report != "" {
				reported++
			}
		}
	}
	if kept == 0 || kept == 48 || reported == kept ||
		!strings.Contains(block.Omitted, fmt.Sprintf("the last %d of 48 TASKs; the final reports of %d listed TASKs", 48-kept, kept-reported)) ||
		!strings.Contains(block.Omitted, "core reads stopped at 48") {
		t.Fatalf("the cut is not named: kept %d, omitted %q", kept, block.Omitted)
	}

	var small goalBatchBlock
	if err := json.Unmarshal(goalBatchesBlock(batches[:1], "", 1<<20), &small); err != nil || small.Omitted != "" || len(small.Batches[0].Tasks) != 16 {
		t.Fatalf("a block within its budget left something out: %v %q", err, small.Omitted)
	}
	for _, task := range small.Batches[0].Tasks {
		if !strings.HasSuffix(task.Report, " [truncated]") || len(task.Report) > goalBatchReport+len(" [truncated]") {
			t.Fatalf("a long report was not cut to its own limit: %d bytes", len(task.Report))
		}
	}
}

func TestTheClosingComparisonCarriesItsTasksCommands(t *testing.T) {
	f, _, a, b, _ := batchComparison(t, true)
	f.append(b, "tool_started", map[string]any{"tool_call": map[string]any{"id": "ui-check", "name": "run_command"}})
	start := f.append(b, "command_started", map[string]any{"command": map[string]any{"receipt": map[string]any{"outcome": "started"}}})
	finished := f.append(b, "command_finished", map[string]any{"command": map[string]any{"started_sequence": start.Sequence,
		"receipt": map[string]any{"tool_call_id": "ui-check", "argv": []string{"node", "check-toggle.js"}, "cwd": "/work", "outcome": "exited",
			"exit_code": 0, "output_state": "complete", "dropped_bytes": 0, "output": []byte("toggle switched dark and back\n")}}})
	f.append(b, "command_finished", map[string]any{"command": map[string]any{"started_sequence": start.Sequence,
		"receipt": map[string]any{"tool_call_id": "no-call", "argv": []string{"true"}, "cwd": "/work", "outcome": "exited",
			"exit_code": 0, "output_state": "complete", "dropped_bytes": 0}}})
	f.append(b, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": "I verified the toggle."}})
	comparing := f.expect("submit")
	request, bundle := comparisonBundle(t, comparing)
	var carried []goalTaskCommand
	if err := json.Unmarshal(bundle[goalTaskEvidenceField], &carried); err != nil || len(carried) != 2 {
		t.Fatalf("the comparison does not carry the TASK's two commands: %s %v", bundle[goalTaskEvidenceField], err)
	}
	last := carried[1]
	if last.RunID != b || last.Sequence != finished.Sequence || !last.Successful || last.Output != "toggle switched dark and back\n" ||
		slices.ContainsFunc(carried, func(c goalTaskCommand) bool { return slices.Equal(c.Argv, []string{"true"}) }) ||
		!strings.Contains(request.Instructions, goalTaskEvidenceInstruction) {
		t.Fatalf("the comparison does not carry exactly the TASK's command: %s", bundle[goalTaskEvidenceField])
	}
	evidence := []protocol.IntentEvidenceRef{{RunID: a, Sequence: 6}}
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
		Subject:         protocol.IntentEvidenceRef{RunID: request.SourceRunID, Sequence: request.SourceSequence},
		ReviewReference: request.ReviewReference}
	report.Criteria = append(report.Criteria,
		protocol.IntentVerdict{ID: "c1", Verdict: "met", Reason: "The TASK's browser check passed.", Evidence: []protocol.IntentEvidenceRef{{RunID: b, Sequence: finished.Sequence}}},
		protocol.IntentVerdict{ID: "c2", Verdict: "met", Reason: "Fixture assessment.", Evidence: evidence})
	for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
		report.Quality = append(report.Quality, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "Fixture assessment.", Evidence: evidence})
	}
	f.submit(comparing, protocol.IntentComparisonFence+"\n"+string(goalRaw(report))+"\n```", false)
	f.expect("accept")
}
