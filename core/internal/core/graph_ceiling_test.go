package core_test

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
)

func TestCeilingLeadPolicyProcess(t *testing.T) {
	if !slices.Contains(os.Args, "ceiling-lead-fixture") {
		return
	}
	var in core.GoalPolicyInput
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		t.Fatal(err)
	}
	req := in.Goal.Spec.Template
	req.Mode, req.Evidence, req.AllowExec, req.AllowWrite = "plan", nil, false, false
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	decision := core.GoalDecision{Kind: "submit", Sequence: in.Goal.Sequence, PolicySHA: in.Goal.Policy.SHA256, Payload: payload}
	if in.Goal.LastResult != nil {
		decision.Kind, decision.Payload = "hold", json.RawMessage(`{"reason":"fixture finished"}`)
	}
	if err := json.NewEncoder(os.Stdout).Encode(decision); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestGoalCeilingRequiresTemplateAndGoalExec(t *testing.T) {
	engine := budgetEngine(t, backend{})
	input := request(t)
	input.Mode = "work"
	input.Evidence = &evidence.Scope{Paths: []string{"."}, GraphPlan: &evidence.GraphPlan{RequiredInputs: []string{}, AnchorCeiling: true}}
	spec := goalSpec(t, engine, input)
	for _, templateExec := range []bool{true, false} {
		spec.Template.AllowExec, spec.Grants.Exec = templateExec, !templateExec
		if _, err := engine.CreateGoal(t.Context(), spec); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("admitted ceiling with template exec=%v, goal exec=%v: %v", templateExec, !templateExec, err)
		}
	}
}
