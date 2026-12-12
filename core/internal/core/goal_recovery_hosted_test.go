package core_test

import (
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalRecoveryKeepsHostedStartWithoutFinalOutcomeUnconfirmed(t *testing.T) {
	f := newGoalRecoveryFixtureWithProgress(t, &provider.Progress{
		Kind: provider.ProgressToolCall, CallID: "started-image", Name: "image_generation", Text: "{}"})

	review := f.review(t, "inspect-hosted")

	if !slices.Equal(review.AllowedActions, []string{"defer"}) || len(review.Confirmed) != 1 ||
		!slices.ContainsFunc(review.Unconfirmed, func(limit core.GoalRecoveryLimit) bool {
			return limit.Kind == "external_outcome_unknown" && limit.RunID == f.goal.UncertainRun && limit.Sequence != 0
		}) {
		t.Fatalf("hosted start was treated as a closed local-file case: %+v", review)
	}
	_, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("consume-hosted", review.ReviewID))
	requireRecoveryCode(t, err, "recovery_effects_unconfirmed")
	if f.calls.Load() != 2 {
		t.Fatalf("review replayed the interrupted provider call: %d", f.calls.Load())
	}
}

func TestGoalRecoveryKeepsUnfinishedHostedRequestWithoutPreviewUnconfirmed(t *testing.T) {
	f := newGoalRecoveryFixtureCase(t, nil, nil, nil, func(config *core.Config) {
		config.Backends[provider.OpenAI] = imageBackend{config.Backends[provider.OpenAI].(backend)}
	})
	_, events, _, err := f.engine.Snapshot(f.goal.UncertainRun, 0)
	if err != nil {
		t.Fatal(err)
	}
	var offered uint64
	for _, event := range events {
		if event.ModelRequest != nil && event.ModelRequest.ImageGeneration {
			offered = event.Sequence
		}
		if event.ToolPreview != nil {
			t.Fatal("fixture unexpectedly recorded a hosted preview")
		}
	}
	if offered == 0 {
		t.Fatal("fixture never offered the hosted tool")
	}

	review := f.review(t, "unfinished-hosted")

	if !slices.Equal(review.AllowedActions, []string{"defer"}) ||
		!slices.ContainsFunc(review.Unconfirmed, func(limit core.GoalRecoveryLimit) bool {
			return limit.Kind == "external_outcome_unknown" && limit.Sequence == offered
		}) || f.calls.Load() != 2 {
		t.Fatalf("unfinished hosted attempt was mistaken for no external effect: %+v", review)
	}
}
