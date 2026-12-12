package core

import (
	"errors"
	"testing"
)

func TestGoalReflectionGrantDoesNotAuthorizeOrdinaryMemorySubmissions(t *testing.T) {
	goal := goalJournalFixture(t).goal
	goal.Grants.MemoryWrite = true
	goal.Spec.Template.Mode, goal.Spec.Template.MemoryScope = "work", "workspace"
	goal.Spec.Template.AllowMemoryWrite = false
	request := goal.Spec.Template
	request.AllowMemoryWrite = true
	request.Goal = &GoalReference{ID: goal.ID, OperationID: "ordinary-submit"}
	pin := goal.Intent.Reference()
	request.Intent = &pin
	if _, err := normalizeGoalSubmission(goal, request); !errors.Is(err, ErrConflict) {
		t.Fatalf("internal reflection grant authorized ordinary memory writes: %v", err)
	}
	request.AllowMemoryWrite = false
	if _, err := normalizeGoalSubmission(goal, request); err != nil {
		t.Fatalf("read-only memory submission refused: %v", err)
	}
	goal.Spec.Template.AllowMemoryWrite, request.AllowMemoryWrite = true, true
	if _, err := normalizeGoalSubmission(goal, request); err != nil {
		t.Fatalf("explicit template memory authority was lost: %v", err)
	}
}
