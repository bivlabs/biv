package core

import (
	"testing"
	"time"
)

func TestCompactionTimeLimitFollowsTheSourceSize(t *testing.T) {
	for _, test := range []struct {
		sourceBytes int
		want        time.Duration
	}{
		{0, 2 * time.Minute},
		{4 * 60_000, 2 * time.Minute},
		{4 * 100_000, 200 * time.Second},
		{4 * 2_000_000, 30 * time.Minute},
	} {
		if got := compactionBudget(test.sourceBytes); got != test.want {
			t.Errorf("%d source bytes: %s, want %s", test.sourceBytes, got, test.want)
		}
	}
}
