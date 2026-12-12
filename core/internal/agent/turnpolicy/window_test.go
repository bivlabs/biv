package turnpolicy

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/quota"
)

func TestResearchBudgetUsesLatestApplicableAccountWindow(t *testing.T) {
	now := time.Unix(200, 0)
	past := now.Add(-time.Second)
	for _, tc := range []struct {
		used float64
		want int
	}{{50, 8}, {80, 4}, {84, 2}, {85, 0}, {99, 0}} {
		status := []quota.Status{{Provider: "p", Auth: "oauth", BindingID: "a", ObservedAt: now.Add(-time.Hour), Windows: []quota.Window{{Name: "all", UsedPercent: 99}}}, {Provider: "p", Auth: "oauth", BindingID: "b", ObservedAt: now.Add(time.Second), Windows: []quota.Window{{Name: "all", UsedPercent: 99}}}, {Provider: "p", Auth: "oauth", BindingID: "a", ObservedAt: now, Windows: []quota.Window{{Name: "seven_day_other", UsedPercent: 100}, {Name: "expired", UsedPercent: 100, ResetAt: &past}, {Name: "five_hour", UsedPercent: 5}, {Name: "weekly", UsedPercent: tc.used}}}}
		window := quota.LimitingWindow(status, "p", "oauth", "a", "model", now)
		if window == nil {
			t.Fatal("missing window")
		}
		if got := ResearchBudget(&window.UsedPercent, 10); got != tc.want {
			t.Errorf("used %v: got %d, want %d", tc.used, got, tc.want)
		}
		if window := quota.LimitingWindow(status, "p", "oauth", "missing", "model", now); window != nil {
			t.Fatal("wrong account")
		}
		if got := ResearchBudget(nil, 10); got != 4 {
			t.Errorf("unknown=%d", got)
		}
	}
}
