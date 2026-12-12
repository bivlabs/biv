package turnpolicy

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/quota"
)

func TestDelegationBudget(t *testing.T) {
	now := time.Unix(200, 0)
	for _, tc := range []struct {
		name            string
		used            float64
		age             time.Duration
		stop, rounds    int
		submitted, want HelperBudget
	}{
		{"stop-before-band", 50, 0, 50, 10, HelperBudget{}, HelperBudget{}},
		{"unknown", -1, 0, 0, 10, HelperBudget{}, HelperBudget{1, 9}},
		{"stale", 5, quota.FreshFor + time.Second, 0, 10, HelperBudget{}, HelperBudget{1, 9}},
		{"below-twenty", 80.1, 0, 10, 10, HelperBudget{}, HelperBudget{1, 9}},
		{"twenty", 80, 0, 10, 10, HelperBudget{}, HelperBudget{2, 9}},
		{"fifty", 50, 0, 10, 10, HelperBudget{}, HelperBudget{4, 9}},
		{"reserved", 10, 0, 5, 1, HelperBudget{}, HelperBudget{}},
		{"explicit", 30, 0, 10, 0, HelperBudget{2, 5}, HelperBudget{2, 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s *quota.Status
			if tc.used >= 0 {
				s = &quota.Status{ObservedAt: now.Add(-tc.age), Windows: []quota.Window{
					{Name: "weekly", UsedPercent: 0}, {Name: "five_hour", UsedPercent: tc.used}, {Name: "seven_day_other", UsedPercent: 100},
				}}
			}
			got := DelegationBudget(s, "model", now, tc.stop, tc.rounds, tc.submitted, "")
			if got != tc.want || got.MaxTasks > 0 && got.TaskTurns == 0 {
				t.Fatalf("budget %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDelegationBudgetFollowsTheStatedScale(t *testing.T) {
	now := time.Unix(200, 0)
	scales := []looprules.Scale{"", looprules.SmallChange, looprules.Feature, looprules.NewProduct}
	for _, tc := range []struct {
		name string
		used float64
		want [4]int
	}{
		{"half or more left", 50, [4]int{4, 2, 4, 6}},
		{"a fifth or more left", 80, [4]int{2, 1, 2, 3}},
		{"less than a fifth left", 80.1, [4]int{1, 1, 1, 1}},
		{"unknown", -1, [4]int{1, 1, 1, 1}},
		{"at the stop line", 90, [4]int{0, 0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s *quota.Status
			if tc.used >= 0 {
				s = &quota.Status{ObservedAt: now, Windows: []quota.Window{{Name: "five_hour", UsedPercent: tc.used}}}
			}
			for i, scale := range scales {
				if got := DelegationBudget(s, "model", now, 10, 0, HelperBudget{}, scale).MaxTasks; got != tc.want[i] {
					t.Fatalf("scale %q: %d helpers, want %d", scale, got, tc.want[i])
				}
			}
		})
	}
	half := &quota.Status{ObservedAt: now, Windows: []quota.Window{{Name: "five_hour", UsedPercent: 0}}}
	for _, tc := range []struct {
		submitted HelperBudget
		rounds    int
		want      int
	}{{HelperBudget{MaxTasks: 3}, 0, 3}, {HelperBudget{MaxTasks: 8}, 0, 6}, {HelperBudget{}, 3, 2}, {HelperBudget{TaskTurns: 1}, 0, 1}} {
		if got := DelegationBudget(half, "model", now, 10, tc.rounds, tc.submitted, looprules.NewProduct).MaxTasks; got != tc.want {
			t.Fatalf("submitted %+v rounds %d: %d helpers, want %d", tc.submitted, tc.rounds, got, tc.want)
		}
	}
}

func TestScaledHelpersCap(t *testing.T) {
	scaled := &ScaledHelpers{SmallChange: 2, NewProduct: 6}
	for scale, want := range map[looprules.Scale]int{"": 4, looprules.SmallChange: 2, looprules.Feature: 4, looprules.NewProduct: 6} {
		if got := scaled.Cap(4, scale); got != want {
			t.Fatalf("scale %q: %d, want %d", scale, got, want)
		}
		if got := (*ScaledHelpers)(nil).Cap(4, scale); got != 4 {
			t.Fatalf("no scaled values, scale %q: %d", scale, got)
		}
	}
}

func TestReadShareNeverPassesWhatIsLeft(t *testing.T) {
	for left := -1; left <= 24; left++ {
		for helpers := 0; helpers <= 6; helpers++ {
			s := ReadShare(left, helpers)
			if s < 0 || helpers > 0 && left > 0 && helpers*s > left-s || (left <= 0 || helpers == 0) && s != 0 {
				t.Fatalf("left %d helpers %d: share %d", left, helpers, s)
			}
		}
	}
	if got := ReadShare(24, 3); got != 6 {
		t.Fatalf("24 left, 3 helpers: share %d", got)
	}
}
