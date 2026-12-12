package core_test

import (
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestGoalRecoveryExplainsOperationalLimitsWithoutSpendingExecutionBudget(t *testing.T) {
	for _, scenario := range []string{"spent model and run budget", "spent decision budget", "expired deadline"} {
		t.Run(scenario, func(t *testing.T) {
			f := newGoalRecoveryFixture(t)
			code := ""
			if scenario == "expired deadline" {
				instant := f.goal.Limits.Deadline.Add(time.Minute)
				f.config.Clock = func() time.Time { return instant }
				f.reopen(t, false)
				code = "recovery_deadline_exceeded"
			} else {
				limits := f.goal.Limits
				limits.Runs, limits.ModelCalls = f.goal.Usage.Runs, f.goal.Usage.ModelCalls
				if scenario == "spent decision budget" {
					limits.Decisions = f.goal.Usage.Decisions
					code = "recovery_decision_budget_exhausted"
				}
				event, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, core.GoalChange{
					RequestID: "budget", ExpectedControl: f.goal.ControlRevision, Action: "budget", Limits: &limits})
				if err != nil {
					t.Fatal(err)
				}
				f.goal = *event.Goal
			}

			review := f.review(t, "inspect")

			if f.calls.Load() != 2 || len(review.Confirmed) != 1 {
				t.Fatalf("budget inspection ran work or lost file facts: %+v calls=%d", review, f.calls.Load())
			}
			if code == "" {
				if !slices.Equal(review.AllowedActions, []string{"defer", "resume"}) || len(review.Unconfirmed) != 0 {
					t.Fatalf("old receipt demanded a fresh model or run reservation: %+v", review)
				}
				event, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("consume", review.ReviewID))
				if err != nil || event.Goal.Usage != f.goal.Usage || event.Goal.Operation != nil {
					t.Fatalf("consumption demanded fresh execution budget: %+v %v", event, err)
				}
				return
			}
			if !slices.Equal(review.AllowedActions, []string{"defer"}) ||
				!slices.ContainsFunc(review.Unconfirmed, func(limit core.GoalRecoveryLimit) bool { return limit.Kind == code }) {
				t.Fatalf("operational restriction was hidden or called an unknown effect: %+v", review)
			}
			_, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("consume", review.ReviewID))
			requireRecoveryCode(t, err, code)
		})
	}
}
