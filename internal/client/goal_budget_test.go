package client

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalBudgetShowsCurrentCeilingWithoutChangingGrantedLimits(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTurns = 6
	f.goal.Limits.ModelCalls, f.goal.Usage.ModelCalls = 14, 12
	f.goal.Spec.Commands = []protocol.GoalCommandGrant{{Argv: []string{"go", "test", "./..."}, Cwd: "/work"}}
	request, err := goalRequest(f.goal, "plan", "Inspect only.", "Task")
	if err != nil {
		t.Fatal(err)
	}
	_, data, found := strings.Cut(request.Instructions, goalBudgetHeader)
	var budget struct {
		Version            int                         `json:"version"`
		RunTurnLimit       int                         `json:"run_turn_limit"`
		RemainingGoalCalls int                         `json:"remaining_goal_calls"`
		AvailableTurns     int                         `json:"available_turns"`
		OutputTokenHint    int                         `json:"output_token_hint"`
		RoutineCommands    []protocol.GoalCommandGrant `json:"routine_commands"`
		WorkGrantCeiling   *protocol.GoalGrants        `json:"build_grant_ceiling"`
	}
	if !found || json.Unmarshal([]byte(data), &budget) != nil || budget.Version != 2 ||
		budget.RunTurnLimit != 6 || budget.RemainingGoalCalls != 2 || budget.AvailableTurns != 2 ||
		budget.OutputTokenHint != f.goal.Spec.Template.MaxTokens || request.MaxTurns != 6 ||
		len(budget.RoutineCommands) != 1 || budget.RoutineCommands[0].Cwd != "/work" ||
		!slices.Equal(budget.RoutineCommands[0].Argv, f.goal.Spec.Commands[0].Argv) ||
		budget.WorkGrantCeiling == nil || *budget.WorkGrantCeiling != f.goal.Grants ||
		request.AllowExec || request.AllowWrite || request.AllowMemoryWrite {
		t.Fatalf("budget data changed authority or lost the actual remaining limit: %+v %+v", request, budget)
	}
	f.goal.Grants = protocol.GoalGrants{}
	request, err = goalRequest(f.goal, "plan", "Inspect only.", "Task")
	if err != nil {
		t.Fatal(err)
	}
	_, data, found = strings.Cut(request.Instructions, goalBudgetHeader)
	if !found || json.Unmarshal([]byte(data), &budget) != nil ||
		budget.WorkGrantCeiling == nil || *budget.WorkGrantCeiling != f.goal.Grants ||
		request.AllowExec || request.AllowWrite || request.AllowMemoryWrite {
		t.Fatalf("read-only goal acquired an implementation grant: %+v %+v", request, budget)
	}
}
