package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func recoveryStoreEvent(t *testing.T, j *goalJournal) GoalEvent {
	t.Helper()
	goal, err := j.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	goal.State, goal.UncertainRun = GoalHeld, "interrupted"
	request := goal.Spec.Template
	request.RequestID, request.Prompt = "operation", strings.Repeat("x", 16384)
	request.Goal = &GoalReference{ID: goal.ID, OperationID: "operation"}
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	goal.Operation = &GoalOperation{ID: "operation", RequestID: "operation", Kind: "submit",
		PolicySHA: goal.Policy.SHA256, Payload: payload}
	goal.LastResult = &GoalOperationResult{OperationID: "operation", Kind: "submit", Outcome: "interrupted",
		Receipt: json.RawMessage(`{"run_id":"interrupted","sequence":2,"state":"interrupted"}`)}
	if _, err := j.append(GoalEvent{Kind: "operation_result", Goal: &goal}); err != nil {
		t.Fatal(err)
	}
	goal, err = j.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	record := goalRecoveryRecord{
		Request: GoalRecoveryRequest{RequestID: "review", ExpectedControl: goal.ControlRevision, UncertainRun: goal.UncertainRun},
		Review: GoalRecoveryReview{Version: 1, ReviewID: "review", GoalID: goal.ID, Sequence: goal.Sequence + 1,
			ControlRevision: goal.ControlRevision, UncertainRun: goal.UncertainRun, OperationID: goal.Operation.ID,
			Confirmed: []GoalRecoveryFact{}, Unconfirmed: []GoalRecoveryLimit{{Kind: "no_closed_local_evidence"}},
			AllowedActions: []string{"defer"}},
		Binding: goalRecoveryBinding{Epoch: "private-engine-epoch", Operation: *goal.Operation,
			Intent: goal.Intent.Reference(), Policy: goal.Policy, Result: *goal.LastResult,
			Runs:  []goalRecoveryRun{{RunID: "interrupted", Through: 2, Complete: true, SHA256: strings.Repeat("a", 64)}},
			Files: []goalRecoveryFile{}}}
	return GoalEvent{Kind: "recovery_reviewed", Goal: &goal, Recovery: &record, Actor: "local_api", Human: "unverified"}
}

func TestRecoveryLedgerPreservesEveryExistingProjectionBoundary(t *testing.T) {
	cases := []struct {
		name   string
		change func(*GoalEvent)
	}{
		{"control revision", func(event *GoalEvent) { event.Goal.ControlRevision++ }},
		{"spent usage", func(event *GoalEvent) { event.Goal.Usage.Runs++ }},
		{"admitted template", func(event *GoalEvent) { event.Goal.Spec.RequestID = "substituted" }},
		{"automatic activation", func(event *GoalEvent) { event.Goal.State = GoalActive }},
		{"ordinary control", func(event *GoalEvent) {
			event.Change = &GoalChange{RequestID: "control", ExpectedControl: 1, Action: "resume"}
		}},
		{"resource reservation", func(event *GoalEvent) {
			event.Spend = &GoalSpend{RequestID: "spend", Resource: "run"}
		}},
		{"unconfirmed resume", func(event *GoalEvent) { event.Recovery.Review.AllowedActions = []string{"defer", "resume"} }},
		{"missing epoch", func(event *GoalEvent) { event.Recovery.Binding.Epoch = "" }},
		{"different interrupted result", func(event *GoalEvent) { event.Recovery.Binding.Result.Outcome = "succeeded" }},
		{"different original operation", func(event *GoalEvent) { event.Recovery.Binding.Operation.ID = "other" }},
		{"foreign confirmed source", func(event *GoalEvent) {
			event.Recovery.Review.Confirmed = []GoalRecoveryFact{{Kind: "command_finished", RunID: "foreign", Sequence: 1, ExitCode: new(int)}}
		}},
		{"foreign limitation source", func(event *GoalEvent) {
			event.Recovery.Review.Unconfirmed = []GoalRecoveryLimit{{Kind: "external_outcome_unknown", RunID: "foreign", Sequence: 1}}
		}},
		{"fact beyond bound cursor", func(event *GoalEvent) {
			event.Recovery.Review.Confirmed = []GoalRecoveryFact{{Kind: "command_finished", RunID: "interrupted", Sequence: 3, ExitCode: new(int)}}
		}},
		{"unbound confirmed file", func(event *GoalEvent) {
			event.Recovery.Review.Confirmed = []GoalRecoveryFact{{Kind: "file_applied_and_matches",
				RunID: "interrupted", Path: "unbound.txt", StartedSequence: 1, FinishedSequence: 2}}
		}},
		{"public reference without proof", func(event *GoalEvent) {
			event.Recovery, event.RecoveryReviewRef = nil, &GoalRecoveryRef{ReviewID: "review", ControlRevision: 1}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			j := goalJournalFixture(t)
			event := recoveryStoreEvent(t, j)
			before, err := j.file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			projection, err := j.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			test.change(&event)

			_, err = j.append(event)

			after, statErr := j.file.Stat()
			if err == nil || statErr != nil || before.Size() != after.Size() ||
				!reflect.DeepEqual(j.goal, projection) || len(j.reviews) != 0 {
				t.Fatalf("invalid recovery row changed durable or live state: error=%v stat=%v", err, statErr)
			}
		})
	}
}

func TestRecoveryCapacityFailureDropsTheLiveConsumptionBinding(t *testing.T) {
	j := goalJournalFixture(t)
	event := recoveryStoreEvent(t, j)
	if _, err := j.append(event); err != nil {
		t.Fatal(err)
	}
	j.recoveryRootID = "review"
	j.bytes = maxGoalJournalBytes - 4096
	err := invalidateRecoveryLocked(t.Context(), j, "review", GoalRecoveryAccess{})

	_, state, exists := j.recoveryRecord("review")
	if err == nil || !exists || state.status != "current" || j.recoveryRootID != "" {
		t.Fatalf("capacity failure preserved a live proof or claimed durable retirement: state=%+v root=%q error=%v",
			state, j.recoveryRootID, err)
	}
}

func TestRecoveryLedgerPublishesRetirementOnlyAfterDurableAppend(t *testing.T) {
	for _, action := range []string{"review", "invalidation"} {
		t.Run(action, func(t *testing.T) {
			j := goalJournalFixture(t)
			event := recoveryStoreEvent(t, j)
			if action == "invalidation" {
				if _, err := j.append(event); err != nil {
					t.Fatal(err)
				}
				goal, err := j.snapshot()
				if err != nil {
					t.Fatal(err)
				}
				event = GoalEvent{Kind: "recovery_review_invalidated", Goal: &goal,
					RecoveryInvalidation: &goalRecoveryInvalidation{
						GoalRecoveryRef: GoalRecoveryRef{ReviewID: "review", ControlRevision: goal.ControlRevision},
						Code:            "recovery_review_stale"}, Actor: "local_api", Human: "unverified"}
			}
			sequence := j.goal.Sequence
			if err := j.file.Close(); err != nil {
				t.Fatal(err)
			}

			_, err := j.append(event)

			_, state, exists := j.recoveryRecord("review")
			if err == nil || j.problem == "" || j.goal.Sequence != sequence ||
				action == "review" && exists || action == "invalidation" && (!exists || state.status != "current") {
				t.Fatalf("failed append published a review state: state=%+v exists=%v error=%v", state, exists, err)
			}
		})
	}
}
