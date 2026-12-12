package protocol

import (
	"encoding/json"
	"testing"
)

func TestReadinessCannotClaimReadyWithUnresolvedQuestions(t *testing.T) {
	ready := Readiness{Ready: true, Basis: "The original outcome and observed interfaces are sufficient.",
		Design: DesignChoice{Approach: "Extend the existing function", Reason: "Preserve callers",
			Alternative: "Replace the module", Tradeoff: "Replacement expands the change unnecessarily"}}
	for _, scenario := range []string{"ready", "blocked", "contradiction", "unknown gap", "missing design"} {
		t.Run(scenario, func(t *testing.T) {
			r := ready
			switch scenario {
			case "blocked":
				r.Ready = false
				r.Gaps = []PlanningGap{{Kind: "preference", Question: "Which output format?", Impact: "Determines the consumer interface."}}
			case "contradiction":
				r.Gaps = []PlanningGap{{Kind: "technical", Question: "Which input type?", Impact: "Cannot determine the implementation contract."}}
			case "unknown gap":
				r.Ready = false
				r.Gaps = []PlanningGap{{Kind: "approval_claim", Question: "Approve?", Impact: "Invented authority."}}
			case "missing design":
				r.Design.Reason = ""
			}
			data, err := json.Marshal(Plan{Version: 1, Readiness: &r, Steps: []PlanStep{{ID: "edit", Title: "Make the requested change"}}})
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := ParsePlan(PlanFence + "\n" + string(data) + "\n```")
			valid := scenario == "ready" || scenario == "blocked"
			if (err == nil) != valid {
				t.Fatalf("wrong readiness boundary: %+v %v", parsed, err)
			}
		})
	}
}
