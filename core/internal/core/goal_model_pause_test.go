package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalModelReservationHonorsPauseAndCancelledRun(t *testing.T) {
	for _, scenario := range []string{"paused", "stopped", "held", "expired", "cancelled", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			j, err := openGoalJournal(filepath.Join(t.TempDir(), "goal.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = j.file.Close() })
			j.goal = Goal{ID: "goal", State: GoalActive,
				Spec:   GoalSpec{Template: Request{Auth: provider.OAuth}},
				Limits: GoalLimits{Deadline: time.Now().Add(time.Hour), ModelCalls: 10}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch scenario {
			case "paused":
				j.goal.State = GoalPaused
			case "stopped":
				j.goal.State = GoalStopped
			case "held":
				j.goal.State = GoalHeld
			case "expired":
				j.goal.Limits.Deadline = time.Now().Add(-time.Second)
			case "cancelled":
				cancel()
			}
			engine := &Engine{goals: map[string]*goalJournal{"goal": j},
				runs: map[RunID]*activeRun{"run": {ctx: ctx}}}
			if scenario == "missing" {
				delete(engine.runs, "run")
			}
			run := Run{ID: "run", Request: Request{Goal: &GoalReference{ID: "goal", OperationID: "operation"}}}
			if err := engine.reserveGoalModelCall(run); err == nil || j.goal.Usage.ModelCalls != 0 || j.goal.Sequence != 0 {
				t.Fatalf("blocked goal reserved model work: err=%v goal=%+v", err, j.goal)
			}
		})
	}
}
