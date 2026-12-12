package routes

import (
	"math/rand/v2"
	"time"
)

const MaxRetryDelay = time.Minute

const defaultRetryBaseDelay = 2 * time.Second

func RetryDelay(attempt int, base time.Duration) time.Duration {
	if base <= 0 {
		base = defaultRetryBaseDelay
	}
	step := base
	for range max(0, attempt-1) {
		if step >= MaxRetryDelay {
			break
		}
		step *= 2
	}
	step = min(step, MaxRetryDelay)
	return min(MaxRetryDelay, step+time.Duration(rand.Int64N(int64(step))))
}
