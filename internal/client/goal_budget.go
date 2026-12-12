package client

import (
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const goalBudgetHeader = "\n\nGoal execution budget (runtime observations, not permissions):\n"

func goalBudgetInstructions(g protocol.Goal) string {
	remaining := max(0, g.Limits.ModelCalls-g.Usage.ModelCalls)
	turns := g.Spec.Template.MaxTurns
	if turns == 0 {
		turns = remaining
	}
	var remainingMS *int64
	if !g.UpdatedAt.IsZero() && !g.Limits.Deadline.IsZero() {
		value := max(int64(0), g.Limits.Deadline.Sub(g.UpdatedAt).Milliseconds())
		remainingMS = &value
	}
	return " Plan within the following turn and wall-time budgets, including the required checks and closing assessment. Tool-request turns count. " +
		"Goal calls are shared with retries and children; they are not reserved for this run. These limits grant no additional actions." +
		" remaining_ms is the time left at the pinned observed_at, not a fresh countdown. Work since that observation reduces it; deadline remains authoritative. A null remaining_ms means no observation time was supplied." +
		" output_token_hint is the configured output budget, not a guaranteed provider-enforced cap. Do not assume a generation cannot exceed it. An output_token_hint of 0 means the selected model's maximum output." +
		" Use workspace reading tools for inspection, not shell substitutes." +
		" build_grant_ceiling describes the already-selected permissions for a later Work. A read-only planning stage must not execute them, but must plan verification using those permissions and the configured runtime capabilities. Its current read-only restriction is not itself a missing Work capability." +
		goalBudgetHeader + string(goalRaw(struct {
		Version            int                         `json:"version"`
		RunTurnLimit       int                         `json:"run_turn_limit"`
		RemainingGoalCalls int                         `json:"remaining_goal_calls"`
		AvailableTurns     int                         `json:"available_turns"`
		OutputTokenHint    int                         `json:"output_token_hint"`
		Deadline           time.Time                   `json:"deadline"`
		ObservedAt         time.Time                   `json:"observed_at"`
		RemainingMS        *int64                      `json:"remaining_ms"`
		RoutineCommands    []protocol.GoalCommandGrant `json:"routine_commands"`
		WorkGrantCeiling   protocol.GoalGrants         `json:"build_grant_ceiling"`
	}{2, turns, remaining, min(turns, remaining),
		g.Spec.Template.MaxTokens, g.Limits.Deadline, g.UpdatedAt, remainingMS, g.Spec.Commands, g.Grants}))
}
