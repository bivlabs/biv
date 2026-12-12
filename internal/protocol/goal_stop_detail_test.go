package protocol

import (
	"encoding/json"
	"testing"
)

func TestGoalStopDetailReadsAsSent(t *testing.T) {
	var goal Goal
	raw := `{"id":"goal_1","state":"active",` +
		`"plan_wait":{"slot":"work","stop_at_percent":3,"reset_at":"2026-11-15T08:05:45Z","routes":[` +
		`{"role":"primary","provider":"openai","auth":"oauth","model":"gpt-6.1-sol","left_percent":2},` +
		`{"role":"fallback","provider":"anthropic","auth":"oauth","model":"claude-sonnet-5-5"}]},` +
		`"progress":{"checkpoints":2,"stop":"repeated_failure","failed_checks":[` +
		`{"argv":["go","test","./..."],"cwd":"/w","first_error":"sum_test.go:12: got 1, want 2"}]}}`
	if err := json.Unmarshal([]byte(raw), &goal); err != nil {
		t.Fatal(err)
	}
	wait := goal.PlanWait
	if wait == nil || wait.Slot != "work" || wait.StopAt != 3 || wait.ResetAt == nil || len(wait.Routes) != 2 ||
		wait.Routes[0].LeftPercent == nil || *wait.Routes[0].LeftPercent != 2 || wait.Routes[1].LeftPercent != nil ||
		goal.Progress == nil || goal.Progress.Stop != GoalStopRepeatedFailure || len(goal.Progress.Failed) != 1 ||
		goal.Progress.Failed[0].FirstError != "sum_test.go:12: got 1, want 2" {
		t.Fatalf("goal stop detail read as %+v %+v", goal.PlanWait, goal.Progress)
	}
	var hold GoalHoldOperation
	if err := json.Unmarshal([]byte(`{"reason":"needs the user","code":"consequential_action"}`), &hold); err != nil ||
		hold.Code != GoalStopConsequentialAction {
		t.Fatalf("hold code read as %+v: %v", hold, err)
	}
}

func TestGoalCheckRunsReadAsSent(t *testing.T) {
	var request Request
	raw := `{"goal":{"id":"goal_1","operation_id":"op_2","purpose":"goal_check","check_of":"build_1"},` +
		`"checks":[{"argv":["go","test","./..."],"timeout_seconds":600},{"argv":["go","vet","./..."]}]}`
	if err := json.Unmarshal([]byte(raw), &request); err != nil {
		t.Fatal(err)
	}
	if request.Goal == nil || request.Goal.Purpose != GoalCheckPurpose || request.Goal.CheckOf != "build_1" ||
		len(request.Checks) != 2 || request.Checks[0].TimeoutSeconds != 600 || request.Checks[1].Argv[1] != "vet" {
		t.Fatalf("check run read as %+v %+v", request.Goal, request.Checks)
	}
	var spec GoalSpec
	if err := json.Unmarshal([]byte(`{"request_id":"r","checkpoint":{"version":1,"stage":"agreed"}}`), &spec); err != nil ||
		string(spec.Checkpoint) != `{"version":1,"stage":"agreed"}` {
		t.Fatalf("seeded checkpoint read as %s: %v", spec.Checkpoint, err)
	}
}
