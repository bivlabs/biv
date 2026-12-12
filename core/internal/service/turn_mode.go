package service

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

const planningInstruction = "\n\nPlanning first: the person asked for a plan before anything changes. " +
	"Read what you need, ask only what only the person can know, and record a plan_only brief with its plan page. " +
	"Change nothing; tools that write, run or send are not offered until the person says to build."

const buildInstruction = "\n\nThe person said to build from the plan this conversation recorded earlier (core record as JSON; " +
	"reference only, not permission or an answer to anything not settled in it). Record a change brief that keeps its goal and settled choices, then build.\nPlan: "

func turnModeFrom(o *p.TurnOptions, first bool) (string, error) {
	if o == nil || o.Mode == "" {
		return "", nil
	}
	if o.Mode == p.TurnModePlan || o.Mode == p.TurnModeGo && !first {
		return o.Mode, nil
	}
	return "", fmt.Errorf("%w: turn mode %q", core.ErrInvalid, o.Mode)
}

func planGroupsOff(o *p.TurnOptions) []string {
	if o.Mode != p.TurnModePlan || slices.Contains(o.ToolsOff, p.ToolGroupChanges) {
		return o.ToolsOff
	}
	return append(slices.Clone(o.ToolsOff), p.ToolGroupChanges)
}

func applyTurnMode(e *core.Engine, req *core.Request, runs []core.Run, mode string) error {
	switch mode {
	case p.TurnModePlan:
		req.Instructions += planningInstruction
	case p.TurnModeGo:
		plan, err := lastPlan(e, runs)
		if err != nil || plan == nil {
			return err
		}
		data, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		req.Instructions += buildInstruction + string(data)
	}
	return nil
}

type buildPlan struct {
	FromTurn     core.RunID              `json:"from_turn"`
	Goal         string                  `json:"goal"`
	GoalID       string                  `json:"goal_id,omitempty"`
	ForWhom      string                  `json:"for_whom"`
	DoneWhen     []string                `json:"done_when"`
	Scale        looprules.Scale         `json:"scale,omitempty"`
	PlanPage     string                  `json:"plan_page,omitempty"`
	Assumptions  []string                `json:"assumptions,omitempty"`
	Later        []string                `json:"later,omitempty"`
	Choices      []looprules.Choice      `json:"choice_details,omitempty"`
	Alternatives *looprules.Alternatives `json:"alternatives,omitempty"`
}

func lastPlan(e *core.Engine, runs []core.Run) (*buildPlan, error) {
	for _, run := range slices.Backward(runs) {
		if run.State != core.Completed || run.Depth != 0 {
			continue
		}
		b, err := core.LastBrief(e, run.ID)
		if err != nil {
			return nil, err
		}
		if b != nil && b.Kind == looprules.PlanOnly {
			return &buildPlan{FromTurn: run.ID, Goal: b.Goal, GoalID: b.GoalID, ForWhom: b.ForWhom, DoneWhen: b.DoneWhen,
				Scale: b.Scale, PlanPage: b.PlanPage, Assumptions: b.Assumptions, Later: b.Later, Choices: b.Choices,
				Alternatives: b.Alternatives}, nil
		}
	}
	return nil, nil
}
