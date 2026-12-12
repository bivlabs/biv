package core

import (
	"errors"
	"fmt"
	"testing"
)

func TestSteerRefusalTellsEndedFromPaused(t *testing.T) {
	today := fmt.Errorf("%w: run is no longer accepting instructions", ErrConflict).Error()
	for _, tc := range []struct {
		state   State
		closing bool
		want    error
	}{
		{Completed, false, ErrNotAccepting},
		{Failed, false, ErrNotAccepting},
		{Cancelled, false, ErrNotAccepting},
		{Interrupted, false, ErrNotAccepting},
		{Running, true, ErrNotAccepting},
		{NeedsAnswer, true, ErrNotAccepting},
		{NeedsAnswer, false, ErrPausedForAnswer},
		{AnswerReady, false, ErrPausedForAnswer},
	} {
		err := notAccepting(Run{State: tc.state}, tc.closing)
		if err != tc.want || !errors.Is(err, ErrConflict) || err.Error() != today {
			t.Errorf("%s closing=%v: %v", tc.state, tc.closing, err)
		}
	}
}
