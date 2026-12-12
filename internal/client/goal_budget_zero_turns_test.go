package client

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGoalBudgetShowsTheRemainingCallsForATemplateWithoutARoundLimit(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTurns = 0
	f.goal.Limits.ModelCalls, f.goal.Usage.ModelCalls = 14, 12
	request, err := goalRequest(f.goal, "plan", "Inspect only.", "Task")
	if err != nil {
		t.Fatal(err)
	}
	_, data, found := strings.Cut(request.Instructions, goalBudgetHeader)
	var budget struct {
		RunTurnLimit   int `json:"run_turn_limit"`
		AvailableTurns int `json:"available_turns"`
	}
	if !found || json.Unmarshal([]byte(data), &budget) != nil ||
		budget.RunTurnLimit != 2 || budget.AvailableTurns != 2 || request.MaxTurns != 0 {
		t.Fatalf("a template without a round limit reads as %+v with request max_turns %d", budget, request.MaxTurns)
	}
}
