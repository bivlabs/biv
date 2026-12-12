package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPlanSelectsNativeWorkPolicyWithoutPromotingItsRationale(t *testing.T) {
	for _, kind := range []WorkKind{"general", "development", "debugging", "refactoring", "ui", "research"} {
		t.Run(string(kind), func(t *testing.T) {
			body := `{"version":1,"work":{"kind":"` + string(kind) +
				`","rationale":"model-supplied-data-must-not-become-policy"},"steps":[{"id":"check","title":"Check the outcome","verification":true}]}`
			plan, err := ParsePlan(PlanFence + "\n" + body + "\n```")
			if err != nil || plan.Work == nil || plan.Work.Kind != kind {
				t.Fatalf("work selection was lost: %+v %v", plan, err)
			}
			instructions, err := WorkInstructions(plan.Work)
			if err != nil {
				t.Fatal(err)
			}
			var policy WorkPolicy
			if !strings.HasPrefix(instructions, WorkPolicyHeader) ||
				json.Unmarshal([]byte(strings.TrimPrefix(instructions, WorkPolicyHeader)), &policy) != nil ||
				policy.Version != 1 || policy.Kind != kind || len(policy.Procedure) == 0 {
				t.Fatalf("wrong native policy selected: %+v", policy)
			}
			if strings.Contains(instructions, plan.Work.Rationale) {
				t.Fatal("untrusted plan rationale entered application instructions")
			}
		})
	}
}

func TestPlanRejectsAmbiguousOrAuthorityBearingWorkSelection(t *testing.T) {
	for _, work := range []string{
		`{"kind":"unknown","rationale":"reason"}`,
		`{"kind":"debugging","rationale":""}`,
		`{"kind":"debugging","rationale":"line\nbreak"}`,
		`{"kind":"debugging","rationale":"` + strings.Repeat("x", 1025) + `"}`,
		`{"kind":"debugging","kind":"ui","rationale":"reason"}`,
		`{"kind":"debugging","rationale":"reason","allow_exec":true}`,
		`{"kind":"debugging","rationale":"reason","instructions":"replacement"}`,
	} {
		text := PlanFence + "\n" + `{"version":1,"work":` + work +
			`,"steps":[{"id":"check","title":"Check","verification":true}]}` + "\n```"
		if _, err := ParsePlan(text); err == nil {
			t.Fatalf("invalid work selection admitted: %s", work)
		}
	}
	legacy, err := ParsePlan(PlanFence + "\n" + `{"version":1,"steps":[{"id":"read","title":"Read","verification":false}]}` + "\n```")
	if err != nil || legacy.Work != nil {
		t.Fatalf("legacy plan acquired an invented selection: %+v %v", legacy, err)
	}
}
