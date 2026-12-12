package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalPlanningReadinessBlocksAgreementAndBuild(t *testing.T) {
	for _, kind := range []string{"missing", "technical", "preference", "authority"} {
		t.Run(kind, func(t *testing.T) {
			f := newGoalFixture(t, true)
			plan, err := protocol.ParsePlan(goalPlanReply)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "missing" {
				plan.Readiness = nil
			} else {
				plan.Readiness.Ready = false
				plan.Readiness.Gaps = []protocol.PlanningGap{{Kind: kind, Question: "Which output is required?", Impact: "The output contract differs."}}
			}
			head, _, _ := strings.Cut(goalPlanReply, protocol.PlanFence)
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			id := f.submit(f.expect("submit"), head+protocol.PlanFence+"\n"+string(raw)+"\n```", false)
			decision := f.expect("hold")
			var hold protocol.GoalHoldOperation
			if json.Unmarshal(decision.Payload, &hold) != nil || hold.Reason == "" || f.goal.Usage.Repairs != 0 {
				t.Fatalf("missing readiness was hidden or retried: %+v", decision)
			}
			if kind != "missing" {
				if _, err := f.client.PrepareFromPlan(t.Context(), f.goal.Spec.Template, id); err == nil {
					t.Fatal("standalone Work ignored an explicitly blocked plan")
				}
			}
		})
	}
}
