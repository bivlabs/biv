package client

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGoalBudgetCarriesPinnedDeadlineWithoutChangingRetryPayload(t *testing.T) {
	for _, tc := range []struct {
		name      string
		observed  time.Time
		remaining *int64
	}{
		{"remaining", time.Date(2026, 11, 9, 1, 0, 0, 0, time.UTC), new(int64(75000))},
		{"expired", time.Date(2026, 11, 9, 1, 2, 0, 0, time.UTC), new(int64(0))},
		{"unknown", time.Time{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, true)
			f.goal.UpdatedAt = tc.observed
			f.goal.Limits.Deadline = time.Date(2026, 11, 9, 1, 1, 15, 0, time.UTC)
			request, err := goalRequest(f.goal, "plan", "Inspect.", "Task")
			if err != nil {
				t.Fatal(err)
			}
			_, raw, _ := strings.Cut(request.Instructions, goalBudgetHeader)
			var budget struct {
				Deadline        time.Time `json:"deadline"`
				ObservedAt      time.Time `json:"observed_at"`
				RemainingMS     *int64    `json:"remaining_ms"`
				OutputTokenHint int       `json:"output_token_hint"`
			}
			if json.Unmarshal([]byte(raw), &budget) != nil ||
				!budget.Deadline.Equal(f.goal.Limits.Deadline) || !budget.ObservedAt.Equal(tc.observed) ||
				budget.OutputTokenHint != f.goal.Spec.Template.MaxTokens {
				t.Fatalf("deadline observation or output hint missing: %+v", budget)
			}
			if (budget.RemainingMS == nil) != (tc.remaining == nil) ||
				tc.remaining != nil && *budget.RemainingMS != *tc.remaining {
				t.Fatalf("remaining time = %v, want %v", budget.RemainingMS, tc.remaining)
			}
			retry, err := goalRequest(f.goal, "plan", "Inspect.", "Task")
			if err != nil || string(goalRaw(retry)) != string(goalRaw(request)) ||
				request.Timeout != f.goal.Spec.Template.Timeout || request.MaxTokens != f.goal.Spec.Template.MaxTokens {
				t.Fatal("time observation changed stable retry bytes or admitted limits")
			}
		})
	}
}
