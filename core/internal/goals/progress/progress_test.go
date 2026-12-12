package progress

import (
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/runstate"
)

func TestCheckpoint(t *testing.T) {
	at := time.Unix(10, 0)
	check := Check{Argv: []string{"build"}, CWD: "/work"}
	previous := Progress{At: "op1", Checkpoints: 1, CheckedAt: at, Failed: []Check{check}, Workspace: "tree", Stalled: 1}
	for _, tc := range []struct {
		name, op    string
		observation Observation
		count       int
		stop        string
		err         error
	}{
		{"replayed", "op1", Observation{}, 1, "", nil},
		{"same-check", "op2", Observation{Failed: []Check{{Argv: check.Argv, CWD: check.CWD, FirstError: "different error"}}}, 2, GoalStopRepeatedFailure, ErrGoalStop},
		{"unchanged", "op2", Observation{Workspace: "tree"}, 2, GoalStopNoProgress, ErrGoalStop},
		{"new-advice", "op2", Observation{Failed: []Check{check}, Advice: []Advice{{Run: "advice", Created: at.Add(time.Second)}}}, 2, "", nil},
		{"stale-advice", "op2", Observation{Advice: []Advice{{Run: "advice", Created: at}}}, 1, "", runstate.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Checkpoint(&previous, tc.op, tc.observation)
			if !errors.Is(err, tc.err) || got.Checkpoints != tc.count || got.Stop != tc.stop {
				t.Fatalf("checkpoint = %+v, %v", got, err)
			}
		})
	}
}
func TestLimits(t *testing.T) {
	base := Limits{Runs: 1, ModelCalls: 1, Decisions: 1, Deadline: time.Unix(1, 0)}
	for _, tc := range []struct {
		name  string
		tasks map[string]int
		valid bool
	}{{"default", nil, true}, {"maximum", map[string]int{"slot": 16}, true}, {"too many tasks", map[string]int{"slot": 17}, false}, {"empty slot", map[string]int{"": 1}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			limits := base
			limits.SlotTasks = tc.tasks
			if err := limits.Validate(); (err == nil) != tc.valid || err != nil && !errors.Is(err, runstate.ErrInvalid) {
				t.Fatal(err)
			}
		})
	}
}
