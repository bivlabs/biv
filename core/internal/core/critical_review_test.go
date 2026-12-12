package core

import "testing"

func TestCriticalReviewKeepsIndependentVerdict(t *testing.T) {
	for _, tc := range []struct {
		role, slot string
		want       bool
	}{
		{"review", "", true},
		{"critical-review", "review", true},
		{"critical-review", "work", false},
		{"system-design", "review", false},
	} {
		run := Run{ID: "child", ParentRunID: "lead", State: Completed, TaskRequest: &TaskRequest{Role: tc.role, ModelSlot: tc.slot}}
		if independentVerdict(run) != tc.want {
			t.Errorf("role %s on %s: want independent=%v", tc.role, tc.slot, tc.want)
		}
		run.ParentRunID = run.ID
		if independentVerdict(run) {
			t.Error("self-review is not independent")
		}
	}
}
