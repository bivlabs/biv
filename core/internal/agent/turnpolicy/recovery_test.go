package turnpolicy

import (
	"slices"
	"testing"
)

func TestRecoveryAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		reason          string
		uncertain, open bool
		impact          Impact
		next            []NextChoice
	}{
		{Restarted, false, true, Stopped, []NextChoice{Continue}},
		{Restarted, false, false, Stopped, []NextChoice{StartNew}},
		{Restarted, true, true, Uncertain, []NextChoice{Inspect}},
		{"bad_request", false, true, Stopped, []NextChoice{Revise}},
	} {
		impact, next := Recovery("stop", tc.reason, false, false, tc.uncertain, tc.open)
		if impact != tc.impact || !slices.Equal(next, tc.next) {
			t.Errorf("%s uncertain=%t open=%t: %s %v", tc.reason, tc.uncertain, tc.open, impact, next)
		}
	}
}
