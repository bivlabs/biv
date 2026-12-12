package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
)

func requireRecoveryCode(t *testing.T, err error, code string) {
	t.Helper()
	var refusal *core.GoalRecoveryError
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Fatalf("recovery refusal = %v; want %s", err, code)
	}
}

func TestGoalRecoveryRestartExpiresConsumptionButReplaysHistoricalObservation(t *testing.T) {
	f := newGoalRecoveryFixture(t)
	original := f.review(t, "before-restart")
	f.reopen(t, false)

	replay := f.review(t, "before-restart")
	_, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("after-restart", original.ReviewID))

	if !reflect.DeepEqual(original, replay) || f.calls.Load() != 2 {
		t.Fatalf("historical inspection was changed or executed work: %+v calls=%d", replay, f.calls.Load())
	}
	requireRecoveryCode(t, err, "recovery_review_stale")
	fresh := f.review(t, "after-restart")
	if !slices.Contains(fresh.AllowedActions, "resume") {
		t.Fatalf("new incarnation could not inspect the unchanged case: %+v", fresh)
	}
	if _, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("consume-fresh", fresh.ReviewID)); err != nil {
		t.Fatal(err)
	}
}

func TestGoalRecoveryDetectedChangeCannotBeRestoredIntoOldProof(t *testing.T) {
	for _, replacement := range []bool{false, true} {
		name := "file bytes"
		if replacement {
			name = "same-byte root replacement"
		}
		t.Run(name, func(t *testing.T) {
			f := newGoalRecoveryFixture(t)
			review := f.review(t, "before-change")
			workspace := f.goal.Spec.Template.Workspace
			retained := filepath.Join(t.TempDir(), "retained-root")
			if replacement {
				if err := os.Rename(workspace, retained); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(workspace, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f.path, []byte("applied\n"), 0600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(f.path, []byte("changed\n"), 0600); err != nil {
				t.Fatal(err)
			}

			_, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("detect", review.ReviewID))

			requireRecoveryCode(t, err, "recovery_review_stale")
			if replacement {
				if err := os.Rename(workspace, filepath.Join(t.TempDir(), "replacement-root")); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(retained, workspace); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(f.path, []byte("applied\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err = f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("restored", review.ReviewID))
			requireRecoveryCode(t, err, "recovery_review_stale")
			goal, err := f.engine.Goal(t.Context(), f.goal.ID)
			if err != nil || goal.State != core.GoalHeld || goal.ControlRevision != f.goal.ControlRevision ||
				goal.UncertainRun != f.goal.UncertainRun || f.calls.Load() != 2 {
				t.Fatalf("stale proof changed control or executed work: %+v %v", goal, err)
			}
			events, _, err := f.engine.GoalEvents(t.Context(), f.goal.ID, review.Sequence)
			if err != nil || len(events) != 1 || events[0].Kind != "recovery_review_invalidated" ||
				events[0].RecoveryReviewRef == nil || events[0].RecoveryReviewRef.ReviewID != review.ReviewID {
				t.Fatalf("detected invalidation was not one durable public event: %+v %v", events, err)
			}
		})
	}
}

func TestGoalRecoverySupersessionAndCurrentSourceAuthorityRemainExact(t *testing.T) {
	f := newGoalRecoveryFixture(t)
	first := f.review(t, "first")
	second := f.review(t, "second")
	_, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("old", first.ReviewID))
	requireRecoveryCode(t, err, "recovery_review_superseded")
	request := core.GoalRecoveryRequest{RequestID: first.ReviewID,
		ExpectedControl: f.goal.ControlRevision, UncertainRun: f.goal.UncertainRun}
	denied := core.GoalRecoveryAccess{Run: func(core.RunID) bool { return false }}

	_, replayErr := f.engine.ReviewGoal(t.Context(), f.goal.ID, request, denied)
	_, consumeErr := f.engine.ChangeGoalWithAccess(t.Context(), f.goal.ID, f.resume("new", second.ReviewID), denied)

	if !errors.Is(replayErr, core.ErrGoalRecoveryPermission) || !errors.Is(consumeErr, core.ErrGoalRecoveryPermission) {
		t.Fatalf("replay or consume bypassed source authority: %v %v", replayErr, consumeErr)
	}
	request.ExpectedControl++
	_, err = f.engine.ReviewGoal(t.Context(), f.goal.ID, request, core.GoalRecoveryAccess{})
	requireRecoveryCode(t, err, "request_conflict")
}

func TestGoalRecoveryCommitRefusalLeavesControlAndReceiptUnconsumed(t *testing.T) {
	f := newGoalRecoveryFixture(t)
	review := f.review(t, "guarded")
	before, err := f.engine.Goal(t.Context(), f.goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	entered := false
	access := core.GoalRecoveryAccess{Commit: func(_ context.Context, _ func() error) error {
		entered = true
		return core.ErrGoalRecoveryPermission
	}}

	_, err = f.engine.ChangeGoalWithAccess(t.Context(), f.goal.ID, f.resume("guarded-consume", review.ReviewID), access)

	after, readErr := f.engine.Goal(t.Context(), f.goal.ID)
	if !entered || !errors.Is(err, core.ErrGoalRecoveryPermission) || readErr != nil ||
		!reflect.DeepEqual(before, after) || f.calls.Load() != 2 {
		t.Fatalf("refused final authority guard changed work: before=%+v after=%+v entered=%v error=%v read=%v",
			before, after, entered, err, readErr)
	}
	if _, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("guarded-consume", review.ReviewID)); err != nil {
		t.Fatalf("refused commit consumed the review or request ID: %v", err)
	}
}
