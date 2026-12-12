package client

import (
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalStepRelaysPlanAndBuildThroughTheirModelSlots(t *testing.T) {
	slots := map[string]protocol.Request{
		"plan": {Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5"},
		"work": {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
	}
	f := newGoalFixture(t, true)
	f.goal.Spec.ModelSlots, f.slots = []string{"plan", "work"}, slots
	f.compared()
	if len(f.runs) != 4 {
		t.Fatalf("expected the plan, Work, check and comparison runs, got %d", len(f.runs))
	}
	for id, run := range f.runs {
		r := run["request"].(protocol.Request)
		if r.Goal != nil && r.Goal.Purpose == protocol.GoalCheckPurpose {
			continue
		}
		if slot := protocol.ModeSlot(r.Mode); r.ModelSlot != slot || r.Model != slots[slot].Model {
			t.Fatalf("run %s in mode %s used slot %q on %s", id, r.Mode, r.ModelSlot, r.Model)
		}
	}
}

func TestGoalStepComparesWithTheIntentOnTheReviewSlot(t *testing.T) {
	slots := map[string]protocol.Request{
		"plan":   {Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5"},
		"work":   {Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
		"review": {Provider: "openai", Auth: "oauth", Model: "gpt-6-astra"},
	}
	f := newGoalFixture(t, true)
	f.goal.Spec.ModelSlots, f.slots = []string{"plan", "work", "review"}, slots
	f.compared()
	for id, slot := range map[string]string{"run-1": "plan", "run-2": "work", "run-4": "review"} {
		r := f.runs[id]["request"].(protocol.Request)
		if r.ModelSlot != slot || r.Model != slots[slot].Model {
			t.Fatalf("run %s in mode %s used slot %q on %s, want %s", id, r.Mode, r.ModelSlot, r.Model, slot)
		}
	}
}

func TestGoalStepHoldsOnARunFromASlotTheGoalDoesNotList(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5"}}
	f.submit(f.expect("submit"), goalPlanReply, false)
	f.goal.Spec.ModelSlots = []string{"work"}
	f.expect("hold")
}
