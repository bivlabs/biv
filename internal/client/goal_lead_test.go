package client

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func (f *goalFixture) leadChild(created time.Time, state protocol.State) string {
	return f.buildChild(created, state, f.goal.Spec.Template)
}

func (f *goalFixture) buildChild(created time.Time, state protocol.State, request protocol.Request) string {
	f.t.Helper()
	f.counter++
	id := fmt.Sprintf("run-%d", f.counter)
	pin := f.goal.Intent.Reference()
	request.RequestID, request.Intent = "child-"+id, &pin
	request.Goal = &protocol.GoalReference{ID: f.goal.ID, OperationID: "lead"}
	run := func(state protocol.State, sequence uint64) map[string]any {
		r := assessmentRun(id, state, sequence, request)
		r["created_at"], r["updated_at"] = created, created.Add(10*time.Second)
		return r
	}
	f.runs[id] = run(state, 1)
	f.append(id, "state", map[string]any{"run": run(protocol.Running, 1), "intent": f.goal.Intent})
	f.append(id, "workspace_baseline", map[string]any{"workspace": map[string]any{
		"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": request.Evidence}})
	f.append(id, "tool_started", map[string]any{"tool_call": map[string]any{"id": "test-call", "name": "run_command"}})
	f.append(id, "command_started", map[string]any{"command": map[string]any{"receipt": map[string]any{"outcome": "started"}}})
	f.append(id, "command_finished", map[string]any{"command": map[string]any{"started_sequence": 4,
		"receipt": map[string]any{"tool_call_id": "test-call", "argv": []string{"go", "test", "./..."}, "cwd": "/work",
			"outcome": "exited", "exit_code": 0, "output_state": "complete", "dropped_bytes": 0, "output": "UEFTUw=="}}})
	f.append(id, "message", map[string]any{"message": map[string]any{"role": "tool", "tool_call_id": "test-call", "content": "PASS", "is_error": false}})
	f.append(id, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": "Built the batch."}})
	f.append(id, "state", map[string]any{"run": run(state, uint64(len(f.events[id])+1))})
	return id
}

func (f *goalFixture) lightChild() string {
	request := f.goal.Spec.Template
	request.Provider, request.Auth, request.Model, request.ModelSlot = "anthropic", "oauth", "claude-haiku-5-5", "light"
	request.ModelChoice = &protocol.ModelChoice{Slot: "light", Candidate: "primary", Reason: "primary"}
	return f.planChild(request, "The flag is parsed in sync.go.")
}

func (f *goalFixture) planChild(request protocol.Request, reply string) string {
	f.t.Helper()
	f.counter++
	id := fmt.Sprintf("run-%d", f.counter)
	pin := f.goal.Intent.Reference()
	request.RequestID, request.Intent, request.Mode, request.Evidence = "child-"+id, &pin, "plan", nil
	request.Goal = &protocol.GoalReference{ID: f.goal.ID, OperationID: "lead"}
	f.runs[id] = assessmentRun(id, protocol.Completed, 1, request)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Running, 1, request), "intent": f.goal.Intent})
	f.append(id, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": reply}})
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Completed, uint64(len(f.events[id])+1), request)})
	return id
}

func (f *goalFixture) onSlot(request protocol.Request, slot string) protocol.Request {
	route := f.slots[slot]
	request.Provider, request.Auth, request.Model, request.ModelSlot = route.Provider, route.Auth, route.Model, slot
	request.ModelChoice = &protocol.ModelChoice{Slot: slot, Candidate: "primary", Reason: "primary"}
	return request
}

func TestALeadAcceptsAPlanChildThatContinuesABuildChildsSlot(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{
		"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"},
		"work": {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
	}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	start := time.Date(2026, 11, 18, 13, 51, 0, 0, time.UTC)
	build := f.onSlot(f.goal.Spec.Template, "work")
	a := f.buildChild(start, protocol.Completed, build)
	b := f.buildChild(start, protocol.Completed, build)
	f.submit(first, leadEnd(`{"status":"done"}`), false, a, b)
	check := f.expect("check")
	var operation protocol.GoalCheckOperation
	if err := json.Unmarshal(check.Payload, &operation); err != nil || operation.RunID != a {
		t.Fatalf("the checks are not of the first Work child: %+v %v", operation, err)
	}
	checkID := f.checked(check, 0, "PASS")
	reviewing := f.expect("review")
	var review protocol.GoalReviewOperation
	if err := json.Unmarshal(reviewing.Payload, &review); err != nil || review.RunID != a || len(review.Checks) != 1 {
		t.Fatalf("the review is not of the first Work child: %+v %v", review, err)
	}
	receipt := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(a, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": review.Checks[0], "binding": "same_observed_state", "receipt": receipt}}}})
	f.result(reviewing, "operation-review", ref)
	comparing := f.expect("submit")
	var compare protocol.Request
	if err := json.Unmarshal(comparing.Payload, &compare); err != nil || compare.SourceRunID != a {
		t.Fatalf("the comparison is not of the first Work child: %+v %v", compare, err)
	}
	evidence := []protocol.IntentEvidenceRef{{RunID: a, Sequence: 6}}
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
		Subject:         protocol.IntentEvidenceRef{RunID: compare.SourceRunID, Sequence: compare.SourceSequence},
		ReviewReference: compare.ReviewReference,
		Criteria:        []protocol.IntentVerdict{{ID: "c1", Verdict: "not_verifiable", Reason: "The child holds no record of the relay.", Evidence: evidence}}}
	for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
		report.Quality = append(report.Quality, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "Fixture assessment.", Evidence: evidence})
	}
	f.submit(comparing, protocol.IntentComparisonFence+"\n"+string(goalRaw(report))+"\n```", false)
	repair := f.expect("submit")
	if f.leadTurn(repair); !repair.Repair {
		t.Fatalf("the unmet comparison did not go back to the lead: %+v", repair)
	}
	lookup := build
	lookup.SessionID = a
	evidenceChild := f.planChild(lookup, "Both nodes started together and completed.")
	f.submit(repair, leadEnd(`{"status":"continue"}`), false, evidenceChild)
	if next := f.decide(); next.Kind != "submit" {
		t.Fatalf("a Plan child on its continued session's build slot led to %s: %s", next.Kind, next.Payload)
	}
}

func TestALeadLooksThingsUpOnTheLightSlotOnlyWhenTheGoalHasIt(t *testing.T) {
	for _, light := range []bool{false, true} {
		f := newGoalFixture(t, true)
		f.goal.Spec.Template.MaxTasks = 16
		f.goal.Spec.ModelSlots = []string{"plan", "work"}
		if light {
			f.goal.Spec.ModelSlots = append(f.goal.Spec.ModelSlots, "light")
		}
		f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
		f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
		first := f.expect("submit")
		if request, _ := f.leadTurn(first); strings.Contains(request.Instructions, `model_slot "light"`) != light ||
			!strings.Contains(request.Instructions, `model_slot "work"`) {
			t.Fatalf("with light %v the lead's instructions were %q", light, request.Instructions)
		}
		f.submit(first, leadEnd(`{"status":"continue"}`), false, f.lightChild())
		if next := f.decide(); light && next.Kind != "submit" || !light && next.Kind != "hold" {
			t.Fatalf("with light %v a lookup child on the light slot led to %s: %s", light, next.Kind, next.Payload)
		}
	}
}

func (f *goalFixture) leadTurn(d protocol.GoalDecision) (protocol.Request, protocol.GoalCheckpoint) {
	f.t.Helper()
	var request protocol.Request
	var checkpoint protocol.GoalCheckpoint
	if d.Kind != "submit" || json.Unmarshal(d.Payload, &request) != nil || json.Unmarshal(d.Checkpoint, &checkpoint) != nil ||
		request.Mode != "plan" || request.AllowWrite || request.AllowExec || request.Evidence != nil ||
		request.MaxTasks != 16 || request.TaskTurns != 0 || request.ModelSlot != "plan" ||
		!strings.Contains(request.Instructions, protocol.LeadInstructions(f.goal.Spec.ModelSlots)) || checkpoint.Stage != "leading" || !checkpoint.Lead {
		f.t.Fatalf("not a read-only lead turn on the plan slot: %s %+v %+v", d.Kind, request, checkpoint)
	}
	return request, checkpoint
}

func consultRelay(t *testing.T, slots []string) (*goalFixture, []protocol.CheckRef) {
	t.Helper()
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = slots
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"},
		"consult": {Provider: "anthropic", Auth: "oauth", Model: "consult"}}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	f.submit(first, leadEnd(`{"status":"done"}`), false, f.leadChild(time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC), protocol.Completed))
	checkID := f.checked(f.expect("check"), 1, "--- FAIL: TestSync\n")
	return f, []protocol.CheckRef{{RunID: checkID, Sequence: 3}}
}

var consultSlots = []string{"plan", "work", "consult"}

var goTestCheck = protocol.GoalCheck{Argv: []string{"go", "test", "./..."}, CWD: "/work"}

func TestALeadDecidesOnAConsultBeforeARepeatedRepair(t *testing.T) {
	f, failed := consultRelay(t, consultSlots)
	f.goal.Progress = &protocol.GoalProgress{Failed: []protocol.GoalCheck{goTestCheck}}
	deciding := f.expect("submit")
	if _, checkpoint := f.leadTurn(deciding); deciding.Repair || len(deciding.FailedChecks) != 0 || len(deciding.AdviceRuns) != 0 ||
		checkpoint.PendingRepair == nil || !reflect.DeepEqual(checkpoint.PendingRepair.Failed, failed) {
		t.Fatalf("a repeated failure did not give the lead a turn to reach back: %s %+v", goalRaw(deciding), checkpoint.PendingRepair)
	}
	consult := f.planChild(f.onSlot(f.goal.Spec.Template, "consult"), "The flag parser drops --dry-run.")
	build := f.leadChild(time.Date(2026, 11, 19, 9, 5, 0, 0, time.UTC), protocol.Completed)
	f.submit(deciding, leadEnd(`{"status":"continue"}`), false, consult, build)
	repair := f.expect("submit")
	if _, checkpoint := f.leadTurn(repair); !repair.Repair || !reflect.DeepEqual(repair.FailedChecks, failed) ||
		!reflect.DeepEqual(repair.AdviceRuns, []string{consult}) || checkpoint.PendingRepair != nil {
		t.Fatalf("the held repair did not cite the failed checks and the advice: %s %+v", goalRaw(repair), checkpoint.PendingRepair)
	}
}

func TestARepairGoesOutAtOnceWithoutARepeatedUnadvisedCheck(t *testing.T) {
	for _, tc := range []struct {
		name     string
		slots    []string
		progress *protocol.GoalProgress
	}{
		{"first failure", consultSlots, nil},
		{"already advised", consultSlots,
			&protocol.GoalProgress{Failed: []protocol.GoalCheck{goTestCheck}, Advised: []protocol.GoalCheck{goTestCheck}}},
		{"no consult slot", []string{"plan", "work"}, &protocol.GoalProgress{Failed: []protocol.GoalCheck{goTestCheck}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, failed := consultRelay(t, tc.slots)
			f.goal.Progress = tc.progress
			repair := f.expect("submit")
			if _, checkpoint := f.leadTurn(repair); !repair.Repair || !reflect.DeepEqual(repair.FailedChecks, failed) ||
				len(repair.AdviceRuns) != 0 || checkpoint.PendingRepair != nil {
				t.Fatalf("the repair did not go out at once: %s %+v", goalRaw(repair), checkpoint.PendingRepair)
			}
		})
	}
}

func leadEnd(body string) string {
	return "Reviewed.\n" + protocol.RelayLeadFence + "\n" + body + "\n```"
}

func TestALedRelayChecksItsFirstFinishedBuildChild(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks = 16
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	first := f.expect("submit")
	f.leadTurn(first)
	f.result(first, "operation-cut", map[string]any{"run_id": "run-cut", "sequence": 3, "state": protocol.Interrupted})
	f.goal.LastResult.Outcome = string(protocol.Interrupted)
	cut := f.expect("submit")
	f.leadTurn(cut)
	f.submit(cut, "Looked around.", false)
	missing := f.expect("submit")
	f.leadTurn(missing)
	f.submit(missing, leadEnd(`{"status":"done"}`), false)
	early := f.expect("submit")
	f.leadTurn(early)
	start := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	failed := f.leadChild(start, protocol.Failed)
	later := f.leadChild(start.Add(2*time.Second), protocol.Completed)
	earliest := f.leadChild(start.Add(time.Second), protocol.Completed)
	checkOf := func(d protocol.GoalDecision, stage string) {
		t.Helper()
		var operation protocol.GoalCheckOperation
		var checkpoint protocol.GoalCheckpoint
		if d.Kind != "check" || json.Unmarshal(d.Payload, &operation) != nil || json.Unmarshal(d.Checkpoint, &checkpoint) != nil ||
			operation.RunID != earliest || checkpoint.Stage != stage {
			t.Fatalf("not Biv Core's %s of the first finished Work child: %s %s %s", stage, d.Kind, d.Payload, d.Checkpoint)
		}
	}
	f.submit(early, leadEnd(`{"status":"check","step":"verify"}`), false, failed, later, earliest)
	batch := f.expect("check")
	checkOf(batch, "batch-checking")
	batchID := f.checked(batch, 1, "batch 1 broke the parser")
	reading := f.expect("submit")
	if request, _ := f.leadTurn(reading); !strings.Contains(request.Prompt, "batch 1 broke the parser") {
		t.Fatalf("the batch check's result did not reach the lead: %q", request.Prompt)
	}
	f.submit(reading, leadEnd(`{"status":"continue"}`), false)
	asking := f.expect("submit")
	f.leadTurn(asking)
	f.submit(asking, leadEnd(`{"status":"ask","question":"Which flag name?"}`), false)
	hold := f.expect("hold")
	var held protocol.GoalHoldOperation
	if err := json.Unmarshal(hold.Payload, &held); err != nil || !strings.Contains(held.Reason, "Which flag name?") {
		t.Fatalf("the lead's question did not reach the user: %+v %v", held, err)
	}
	f.result(hold, "operation-hold", map[string]any{})
	f.goal.ControlRevision++
	f.goal.Notes = append(f.goal.Notes, protocol.GoalNote{ControlRevision: f.goal.ControlRevision, Text: "Call it --dry-run."})
	answered := f.expect("submit")
	if request, checkpoint := f.leadTurn(answered); !strings.Contains(request.Prompt, protocol.RelayNotesHeader+"Call it --dry-run.") ||
		checkpoint.NotesSeen != f.goal.ControlRevision {
		t.Fatalf("the user's answer did not reach the lead's next turn: %q %+v", request.Prompt, checkpoint)
	}
	f.submit(answered, leadEnd(`{"status":"done"}`), false)
	check := f.expect("check")
	checkOf(check, "checking")
	f.checked(check, 1, "FAIL")
	repair := f.expect("submit")
	f.leadTurn(repair)
	if !repair.Repair || len(repair.FailedChecks) == 0 {
		t.Fatalf("a failed check did not go back to the lead as a repair: %+v", repair)
	}
	f.submit(repair, leadEnd(`{"status":"done"}`), false)
	recheck := f.expect("check")
	checkOf(recheck, "checking")
	checkID := f.checked(recheck, 0, "PASS")
	reviewing := f.expect("review")
	var review protocol.GoalReviewOperation
	if err := json.Unmarshal(reviewing.Payload, &review); err != nil || review.RunID != earliest || len(review.Checks) != 1 {
		t.Fatalf("the review is not of the first Work child: %+v %v", review, err)
	}
	receipt := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(earliest, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": review.Checks[0], "binding": "same_observed_state", "receipt": receipt}}}})
	f.result(reviewing, "operation-review", ref)
	comparing := f.expect("submit")
	var compare protocol.Request
	if err := json.Unmarshal(comparing.Payload, &compare); err != nil || compare.Mode != "plan" || compare.ReviewReference == nil ||
		compare.ReviewReference.RunID != earliest || compare.SourceRunID != earliest {
		t.Fatalf("the comparison is not bound to the reviewed child: %+v %v", compare, err)
	}
	_, bundle, _ := strings.Cut(compare.Prompt, "\n")
	var carried struct {
		Checks []protocol.IntentEvidenceRef `json:"engine_checks"`
	}
	batchRef := protocol.IntentEvidenceRef{RunID: batchID, Sequence: 3}
	if json.Unmarshal([]byte(bundle), &carried) != nil || len(carried.Checks) != 1 || carried.Checks[0] != batchRef ||
		!strings.Contains(compare.Instructions, "engine_checks holds") {
		t.Fatalf("the comparison does not carry the batch check: %s", bundle)
	}
	evidence := []protocol.IntentEvidenceRef{{RunID: earliest, Sequence: 6}}
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
		Subject:         protocol.IntentEvidenceRef{RunID: compare.SourceRunID, Sequence: compare.SourceSequence},
		ReviewReference: compare.ReviewReference,
		Criteria:        []protocol.IntentVerdict{{ID: "c1", Verdict: "met", Reason: "The reviewed child built it.", Evidence: evidence}}}
	for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
		report.Quality = append(report.Quality, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "Fixture assessment.", Evidence: evidence})
	}
	report.Quality[0].Verdict, report.Quality[0].Evidence = "not_verifiable", []protocol.IntentEvidenceRef{batchRef}
	f.submit(comparing, protocol.IntentComparisonFence+"\n"+string(goalRaw(report))+"\n```", false)
	var accept protocol.GoalAcceptOperation
	if err := json.Unmarshal(f.expect("accept").Payload, &accept); err != nil || accept.RunID != earliest {
		t.Fatalf("acceptance is not of the reviewed child: %+v %v", accept, err)
	}
}

func TestAResumedRelayGoesOnAfterAFailedOrStoppedLeadTurn(t *testing.T) {
	for _, c := range []struct{ outcome, words string }{
		{string(protocol.Failed), "failed"}, {string(protocol.Cancelled), "was stopped"},
	} {
		t.Run(c.outcome, func(t *testing.T) {
			f := newGoalFixture(t, true)
			f.goal.Spec.Template.MaxTasks = 16
			f.goal.Spec.ModelSlots = []string{"plan", "work"}
			f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
			f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
			first := f.expect("submit")
			f.leadTurn(first)
			f.result(first, "operation-ended", map[string]any{"run_id": "run-ended", "sequence": 3, "state": c.outcome})
			f.goal.LastResult.Outcome = c.outcome
			hold := f.expect("hold")
			f.result(hold, "operation-hold", map[string]any{})
			again := f.expect("submit")
			if request, _ := f.leadTurn(again); !strings.Contains(request.Prompt, "Your last turn "+c.words+" before it ended") {
				t.Fatalf("the resumed lead turn does not say how the last one ended: %q", request.Prompt)
			}
		})
	}
	t.Run("build", func(t *testing.T) {
		f := newGoalFixture(t, true)
		build := f.building()
		f.result(build, "operation-build", map[string]any{"run_id": "run-build", "sequence": 3, "state": "failed"})
		f.goal.LastResult.Outcome = string(protocol.Failed)
		hold := f.expect("hold")
		f.result(hold, "operation-hold", map[string]any{})
		f.expect("hold")
	})
}
