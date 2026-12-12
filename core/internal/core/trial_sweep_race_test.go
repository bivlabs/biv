package core

import (
	"context"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/vcs"
)

type trialSweepRefs struct{}

func (trialSweepRefs) PutAway(context.Context, string, string, []vcs.Kept) ([]vcs.Removed, []string, error) {
	return nil, nil, nil
}

func (trialSweepRefs) Restore(context.Context, string, vcs.Removed) (string, error) { return "", nil }

func (trialSweepRefs) Prune(context.Context, string, []vcs.Removed) ([]string, error) {
	return nil, nil
}

func TestTrialSweepReadsRunsUnderTheLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	e := &Engine{runs: map[RunID]*activeRun{}, config: Config{TrialRefs: trialSweepRefs{}}}
	admitted := make(chan struct{})
	go func() {
		defer close(admitted)
		e.mu.Lock()
		delete(e.runs, "admitted")
		e.mu.Unlock()
	}()
	sweepTrials(e)
	select {
	case <-admitted:
	case <-ctx.Done():
		t.Fatal("the writer did not finish")
	}
}
