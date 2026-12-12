package routes

import (
	"testing"
	"time"
)

func TestRetryDelayDoublesFromTheBaseAndStaysWithinAMinute(t *testing.T) {
	for _, test := range []struct {
		attempt   int
		low, high time.Duration
	}{
		{1, 2 * time.Second, 4 * time.Second},
		{2, 4 * time.Second, 8 * time.Second},
		{3, 8 * time.Second, 16 * time.Second},
		{4, 16 * time.Second, 32 * time.Second},
		{5, 32 * time.Second, time.Minute},
		{30, time.Minute, time.Minute},
	} {
		for range 100 {
			if got := RetryDelay(test.attempt, 0); got < test.low || got > test.high {
				t.Fatalf("attempt %d waits %s, want %s..%s", test.attempt, got, test.low, test.high)
			}
		}
	}
	if got := RetryDelay(1, time.Millisecond); got < time.Millisecond || got >= 2*time.Millisecond {
		t.Fatalf("a configured 1 ms base waits %s", got)
	}
}
