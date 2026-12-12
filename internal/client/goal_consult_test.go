package client

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func relayReply(action, reason string) string {
	return "Answer to the user.\n" + protocol.RelayFence + "\n" +
		`{"version":1,"action":"` + action + `","reason":"` + reason + `"}` + "\n```"
}

func (f *goalFixture) noted(text string) (string, protocol.GoalDecision) {
	f.t.Helper()
	build := f.building()
	id := f.submit(build, "Implementation and required tests completed.", true)
	f.goal.ControlRevision++
	f.goal.Notes = append(f.goal.Notes, protocol.GoalNote{ControlRevision: f.goal.ControlRevision, Text: text})
	consult := f.expect("submit")
	var request protocol.Request
	var checkpoint protocol.GoalCheckpoint
	_ = json.Unmarshal(consult.Payload, &request)
	_ = json.Unmarshal(consult.Checkpoint, &checkpoint)
	if request.Mode != "plan" || request.AllowWrite || request.AllowExec || !strings.Contains(request.Prompt, protocol.RelayNotesHeader+text) ||
		request.SourceRunID != id || checkpoint.Stage != "consulting" || checkpoint.Consult == nil ||
		checkpoint.Consult.Stage != "building" || checkpoint.Consult.Result == nil || checkpoint.Consult.Result.Kind != "submit" {
		f.t.Fatalf("the user's note did not go to a read-only Plan on the finished Work: %+v %+v", request, checkpoint)
	}
	return id, consult
}

func TestGoalStepOwnerNoteGoesToPlanOnceAndTheRelayGoesOn(t *testing.T) {
	f := newGoalFixture(t, true)
	id, consult := f.noted("Please also update the README")
	f.submit(consult, relayReply("continue", "Already in scope."), false)
	checkID := f.checked(f.expect("check"), 0, "ok  \tfixture\n")
	review := f.expect("review")
	var operation protocol.GoalReviewOperation
	var checkpoint protocol.GoalCheckpoint
	_ = json.Unmarshal(review.Payload, &operation)
	_ = json.Unmarshal(review.Checkpoint, &checkpoint)
	if operation.RunID != id || !reflect.DeepEqual(operation.Checks, []protocol.CheckRef{{RunID: checkID, Sequence: 3}}) ||
		checkpoint.NotesSeen != f.goal.ControlRevision || checkpoint.Consult != nil {
		t.Fatalf("the relay did not go on with the Work the note paused: %+v %+v", operation, checkpoint)
	}
	command := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(id, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": operation.Checks[0], "binding": "same_observed_state", "receipt": command}}}})
	f.result(review, "operation-review", ref)
	var compare protocol.Request
	_ = json.Unmarshal(f.expect("submit").Payload, &compare)
	if compare.ReviewReference == nil {
		t.Fatalf("Plan read the same note again instead of comparing the reviewed work: %+v", compare)
	}
}

func TestGoalStepOwnerCorrectionStartsABuildWithIt(t *testing.T) {
	f := newGoalFixture(t, true)
	_, consult := f.noted("The flag must keep its old name")
	f.submit(consult, relayReply("repair", "Keep the old flag name and add the new one as an alias."), false)
	build := f.expect("submit")
	var request protocol.Request
	var checkpoint protocol.GoalCheckpoint
	_ = json.Unmarshal(build.Payload, &request)
	_ = json.Unmarshal(build.Checkpoint, &checkpoint)
	if request.Mode != "work" || build.Repair || checkpoint.Stage != "building" || checkpoint.NotesSeen != f.goal.ControlRevision ||
		!strings.Contains(request.Prompt, "The user asked for a correction during the relay. Plan: Keep the old flag name and add the new one as an alias.") {
		t.Fatalf("the user's correction did not start a Work that carries it: %+v %+v", request, checkpoint)
	}
}

func TestGoalStepNoteBeyondTheIntentHoldsAndResumeGoesOn(t *testing.T) {
	f := newGoalFixture(t, true)
	id, consult := f.noted("Also build a web dashboard")
	f.submit(consult, relayReply("hold", "A dashboard is beyond the agreed intent."), false)
	hold := f.expect("hold")
	var held protocol.GoalHoldOperation
	_ = json.Unmarshal(hold.Payload, &held)
	if !strings.Contains(held.Reason, "A dashboard is beyond the agreed intent.") {
		t.Fatalf("the hold does not say why: %q", held.Reason)
	}
	f.result(hold, "operation-hold", map[string]any{"reason": "held"})
	var check protocol.GoalCheckOperation
	if err := json.Unmarshal(f.expect("check").Payload, &check); err != nil || check.RunID != id {
		t.Fatalf("resume did not check the Work the note paused: %+v %v", check, err)
	}
}

func TestGoalStepUnusableAnswerToANoteAsksPlanAgainOnResume(t *testing.T) {
	f := newGoalFixture(t, true)
	_, consult := f.noted("Use the faster parser")
	f.submit(consult, "I read the note.", false)
	hold := f.expect("hold")
	f.result(hold, "operation-hold", map[string]any{"reason": "held"})
	again := f.expect("submit")
	var request protocol.Request
	var checkpoint protocol.GoalCheckpoint
	_ = json.Unmarshal(again.Payload, &request)
	_ = json.Unmarshal(again.Checkpoint, &checkpoint)
	if request.Mode != "plan" || !strings.Contains(request.Prompt, "Use the faster parser") || checkpoint.Stage != "consulting" {
		t.Fatalf("resume did not ask Plan about the note again: %+v %+v", request, checkpoint)
	}
}
