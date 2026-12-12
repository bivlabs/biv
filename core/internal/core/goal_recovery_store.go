package core

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/bivlabs/biv/core/internal/goals/recovery"
	"github.com/bivlabs/biv/core/internal/runstate"
)

const (
	maxRecoveryRuns   = 128
	maxRecoveryEvents = 8192
	maxRecoveryBytes  = 32 << 20
	maxRecoveryFacts  = recovery.MaxFacts
)

func (g *goalJournal) recoveryRecord(id string) (*goalRecoveryRecord, goalRecoveryState, bool) {
	state, found := g.reviews[id]
	if !found {
		return nil, state, false
	}
	return g.events[state.sequence-1].Recovery, state, true
}

func (g *goalJournal) validateRecoveryEvent(event GoalEvent) error {
	fail := func() error { return fmt.Errorf("%w: invalid recovery review record", ErrInvalid) }
	if event.RecoveryReviewRef != nil {
		return fail()
	}
	hasReview := event.Recovery != nil
	hasInvalidation := event.RecoveryInvalidation != nil
	isReview := event.Kind == "recovery_reviewed"
	isInvalidation := event.Kind == "recovery_review_invalidated"
	if hasReview != isReview || hasInvalidation != isInvalidation || hasReview && hasInvalidation {
		return fail()
	}
	if hasReview || hasInvalidation {
		if event.Goal == nil || event.Change != nil || event.Spend != nil || event.Result != nil ||
			event.Decision != nil || event.Invocation != nil || event.Actor != "local_api" ||
			event.Human != "unverified" || g.goal.ID == "" {
			return fail()
		}
		expected := g.goal
		expected.Sequence, expected.UpdatedAt = event.Sequence, event.Time
		if !reflect.DeepEqual(expected, *event.Goal) {
			return fail()
		}
	}
	if hasInvalidation {
		invalidation := event.RecoveryInvalidation
		record, state, found := g.recoveryRecord(invalidation.ReviewID)
		if !found || state.status != "current" || invalidation.Code != "recovery_review_stale" ||
			invalidation.ControlRevision != record.Review.ControlRevision {
			return fail()
		}
	}
	if hasReview {
		record := event.Recovery
		request, review, binding := record.Request, record.Review, record.Binding
		if !safeID.MatchString(request.RequestID) || request.ExpectedControl != g.goal.ControlRevision ||
			request.UncertainRun == "" || request.UncertainRun != g.goal.UncertainRun ||
			g.goal.State != GoalHeld && g.goal.State != GoalPaused || g.goal.Operation == nil ||
			g.goal.LastResult == nil || review.Version != 1 || review.ReviewID != request.RequestID ||
			review.GoalID != event.GoalID || review.Sequence != event.Sequence ||
			review.ControlRevision != request.ExpectedControl || review.UncertainRun != request.UncertainRun ||
			review.OperationID != g.goal.Operation.ID || !safeID.MatchString(binding.Epoch) {
			return fail()
		}
		if _, _, exists := g.recoveryRecord(review.ReviewID); exists ||
			!reflect.DeepEqual(binding.Operation, *g.goal.Operation) ||
			binding.Intent != g.goal.Intent.Reference() || !reflect.DeepEqual(binding.Policy, g.goal.Policy) ||
			!reflect.DeepEqual(binding.Result, *g.goal.LastResult) ||
			binding.Result.OperationID != review.OperationID || binding.Result.Outcome != string(Interrupted) {
			return fail()
		}
		if len(binding.Runs) == 0 || len(binding.Runs) > maxRecoveryRuns ||
			review.Confirmed == nil || review.Unconfirmed == nil ||
			len(review.Confirmed) > maxRecoveryFacts || len(review.Unconfirmed) > maxRecoveryFacts {
			return fail()
		}
		seen := map[RunID]uint64{}
		for _, run := range binding.Runs {
			if !safeID.MatchString(string(run.RunID)) || run.Through == 0 ||
				seen[run.RunID] != 0 || run.Complete && !runstate.ValidSHA256(run.SHA256) ||
				!run.Complete && run.SHA256 != "" {
				return fail()
			}
			seen[run.RunID] = run.Through
		}
		if seen[review.UncertainRun] == 0 ||
			!reflect.DeepEqual(review.Target, recovery.TargetOf(binding.Target)) {
			return fail()
		}
		resumable := slices.Equal(review.AllowedActions, []string{"defer", "resume"})
		if !resumable && !slices.Equal(review.AllowedActions, []string{"defer"}) {
			return fail()
		}
		if resumable && (len(review.Unconfirmed) != 0 || len(binding.Files) == 0 ||
			binding.Target == nil || !binding.Target.Complete || !runstate.ValidSHA256(binding.Target.SHA256)) {
			return fail()
		}
		if resumable && slices.ContainsFunc(binding.Runs, func(run goalRecoveryRun) bool { return !run.Complete }) {
			return fail()
		}
		for _, file := range binding.Files {
			fact := file.Fact
			if fact.Path == "" || fact.StartedSequence == 0 || fact.FinishedSequence <= fact.StartedSequence ||
				seen[fact.RunID] < fact.FinishedSequence ||
				fact.Kind != "file_applied_and_matches" && fact.Kind != "file_not_applied_and_unchanged" {
				return fail()
			}
			if resumable && !slices.Contains(review.Confirmed, fact) {
				return fail()
			}
		}
		if err := recovery.ValidateFacts(record.Review, record.Binding.Runs, record.Binding.Files); err != nil {
			return err
		}
	}
	if event.Change != nil && event.Change.RecoveryReviewID != "" {
		change := event.Change
		record, state, exists := g.recoveryRecord(string(change.RecoveryReviewID))
		if !exists || state.status != "current" || event.Kind != "control" || event.Goal == nil ||
			change.Action != "resume" || change.ExpectedControl != record.Review.ControlRevision ||
			change.ReconciledRun != record.Review.UncertainRun ||
			!slices.Contains(record.Review.AllowedActions, "resume") ||
			event.Goal.Operation != nil || event.Goal.UncertainRun != "" ||
			event.Goal.ReconciledRun != record.Review.UncertainRun ||
			!reflect.DeepEqual(event.Goal.LastResult, &record.Binding.Result) ||
			event.Goal.Usage != g.goal.Usage {
			return fail()
		}
	}
	return nil
}

func (g *goalJournal) indexRecoveryEvent(event GoalEvent) {
	if record := event.Recovery; record != nil {
		if g.reviews == nil {
			g.reviews = map[string]goalRecoveryState{}
		}
		for id, previous := range g.reviews {
			if previous.status == "current" {
				previous.status = "superseded"
				g.reviews[id] = previous
			}
		}
		g.reviews[record.Review.ReviewID] = goalRecoveryState{int(event.Sequence), "current"}
	}
	if invalidation := event.RecoveryInvalidation; invalidation != nil {
		state := g.reviews[invalidation.ReviewID]
		state.status = "invalidated"
		g.reviews[invalidation.ReviewID] = state
	}
	if event.Change != nil {
		for id, state := range g.reviews {
			if state.status != "current" {
				continue
			}
			state.status = "invalidated"
			if id == string(event.Change.RecoveryReviewID) {
				state.status = "consumed"
			}
			g.reviews[id] = state
		}
	}
}
