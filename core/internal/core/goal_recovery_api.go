package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/evidence"
)

func (e *Engine) ReviewGoal(ctx context.Context, id string, input GoalRecoveryRequest, access GoalRecoveryAccess) (GoalRecoveryReview, error) {
	if !safeID.MatchString(input.RequestID) || input.ExpectedControl == 0 || !safeID.MatchString(string(input.UncertainRun)) {
		return GoalRecoveryReview{}, fmt.Errorf("%w: invalid recovery review request", ErrInvalid)
	}
	grants, err := e.recoveryGrants(ctx, id, input.RequestID, access)
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return GoalRecoveryReview{}, err
	}
	if e.closed {
		return GoalRecoveryReview{}, ErrClosed
	}
	j := e.goals[id]
	if j == nil {
		return GoalRecoveryReview{}, ErrGoalNotFound
	}
	if err := checkRecoveryGrantsLocked(recoverySourceIDsLocked(e.runs, e.descendantLocked, j, input.RequestID), grants); err != nil {
		return GoalRecoveryReview{}, err
	}
	if original, _, exists := j.recoveryRecord(input.RequestID); exists {
		if !reflect.DeepEqual(original.Request, input) {
			return GoalRecoveryReview{}, recoveryConflict("request_conflict", "This recovery review ID already names a different request.")
		}
		return cloneRecoveryReview(original.Review)
	}
	goal, err := j.snapshot()
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	if input.ExpectedControl != goal.ControlRevision {
		return GoalRecoveryReview{}, recoveryConflict("revision_conflict", "The goal control revision changed.")
	}
	if input.UncertainRun != goal.UncertainRun {
		return GoalRecoveryReview{}, recoveryConflict("recovery_review_stale", "The named interrupted run is no longer pending.")
	}
	run, err := recoveryRunLocked(e.recovery.goalRuns(e.runs), e.requests, goal)
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	if err := e.reviewIdleLocked(run); err != nil {
		return GoalRecoveryReview{}, err
	}
	if err := recoveryPinsLocked(e.Intents, e.Policies, ctx, goal); err != nil {
		return GoalRecoveryReview{}, err
	}
	if e.recoveryEpoch == "" {
		e.recoveryEpoch = rand.Text()
	}
	record := goalRecoveryRecord{Request: input,
		Review: GoalRecoveryReview{Version: 1, ReviewID: input.RequestID, GoalID: id, Sequence: uint64(len(j.events) + 1),
			ControlRevision: goal.ControlRevision, UncertainRun: run.ID, OperationID: goal.Operation.ID,
			Confirmed: []GoalRecoveryFact{}, Unconfirmed: []GoalRecoveryLimit{}, AllowedActions: []string{"defer"}},
		Binding: goalRecoveryBinding{Epoch: e.recoveryEpoch, Operation: *goal.Operation, Intent: goal.Intent.Reference(),
			Policy: goal.Policy, Result: *goal.LastResult, Runs: []goalRecoveryRun{}, Files: []goalRecoveryFile{}}}
	if err := inspectRecoveryRuns(j.goal.Spec.Template.Workspace, e.runs, e.quarantinedRunLocked, ctx, &record, recoverySourceIDsLocked(e.runs, e.descendantLocked, j, input.RequestID)); err != nil {
		return GoalRecoveryReview{}, err
	}
	root, err := observeRecoveryFiles(j.goal.Spec.Template.Workspace, e.config.Directory, ctx, &record)
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	limits, _, err := recoveryOperationalLimitsLocked(e.now(), e.blockedOperationAdmissionLocked, j, run)
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	record.Review.Unconfirmed = append(record.Review.Unconfirmed, limits...)
	if len(record.Review.Unconfirmed) == 0 {
		record.Review.AllowedActions = append(record.Review.AllowedActions, "resume")
	}
	if err := ctx.Err(); err != nil {
		return GoalRecoveryReview{}, err
	}
	var event GoalEvent
	err = access.commit(ctx, func() error {
		var appendErr error
		event, appendErr = j.append(GoalEvent{Kind: "recovery_reviewed", Goal: &goal, Recovery: &record,
			Actor: "local_api", Human: "unverified"})
		return appendErr
	})
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	j.recoveryRoot, j.recoveryRootID = root, input.RequestID
	return cloneRecoveryReview(event.Recovery.Review)
}

func cloneRecoveryReview(review GoalRecoveryReview) (GoalRecoveryReview, error) {
	raw, err := json.Marshal(review)
	if err != nil {
		return GoalRecoveryReview{}, err
	}
	var copy GoalRecoveryReview
	err = json.Unmarshal(raw, &copy)
	return copy, err
}

func recoveryOperationalLimitsLocked(now time.Time, admission func(*goalJournal, Run) (*GraphAdmissionFailure, error), j *goalJournal, run Run) ([]GoalRecoveryLimit, *GraphAdmissionFailure, error) {
	limits := []GoalRecoveryLimit{}
	goal := j.goal
	if !goal.usableRoute() {
		limits = append(limits, GoalRecoveryLimit{Kind: "recovery_assignment_required"})
	}
	if !now.Before(goal.Limits.Deadline) && goal.Completion == nil {
		limits = append(limits, GoalRecoveryLimit{Kind: "recovery_deadline_exceeded"})
	}
	blocked, err := admission(j, run)
	if err != nil {
		return nil, nil, err
	}
	if blocked == nil && goal.Completion == nil && goal.Usage.Decisions >= goal.Limits.Decisions {
		limits = append(limits, GoalRecoveryLimit{Kind: "recovery_decision_budget_exhausted"})
	}
	return limits, blocked, nil
}

func invalidateRecoveryLocked(ctx context.Context, j *goalJournal, reviewID string, access GoalRecoveryAccess) error {
	record, state, exists := j.recoveryRecord(reviewID)
	if !exists || state.status != "current" {
		return nil
	}
	if j.recoveryRootID == reviewID {
		j.recoveryRootID = ""
	}
	goal, err := j.snapshot()
	if err != nil {
		return err
	}
	return access.commit(ctx, func() error {
		_, err := j.append(GoalEvent{Kind: "recovery_review_invalidated", Goal: &goal,
			RecoveryInvalidation: &goalRecoveryInvalidation{GoalRecoveryRef: GoalRecoveryRef{
				ReviewID: reviewID, ControlRevision: record.Review.ControlRevision}, Code: "recovery_review_stale"},
			Actor: "local_api", Human: "unverified"})
		return err
	})
}

func (e *Engine) ChangeGoalWithAccess(ctx context.Context, id string, change GoalChange, access GoalRecoveryAccess) (GoalEvent, error) {
	if err := ctx.Err(); err != nil {
		return GoalEvent{}, err
	}
	var grants map[RunID]bool
	if change.RecoveryReviewID != "" {
		if change.Action != "resume" {
			return GoalEvent{}, fmt.Errorf("%w: recovery review is only valid for resume", ErrInvalid)
		}
		var err error
		grants, err = e.recoveryGrants(ctx, id, string(change.RecoveryReviewID), access)
		if err != nil {
			return GoalEvent{}, err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return GoalEvent{}, err
	}
	if change.RecoveryReviewID != "" {
		if j := e.goals[id]; j == nil {
			return GoalEvent{}, ErrGoalNotFound
		} else if err := checkRecoveryGrantsLocked(recoverySourceIDsLocked(e.runs, e.descendantLocked, j, string(change.RecoveryReviewID)), grants); err != nil {
			return GoalEvent{}, err
		}
	}
	return e.changeGoalLocked(ctx, id, change, access)
}

func (e *Engine) prepareRecoveryControl(ctx context.Context, j *goalJournal, change GoalChange, access GoalRecoveryAccess) (*GoalOperationResult, *GraphAdmissionFailure, error) {
	reviewID := string(change.RecoveryReviewID)
	record, state, exists := j.recoveryRecord(reviewID)
	if !exists {
		return nil, nil, fmt.Errorf("%w: recovery review", ErrNotFound)
	}
	switch state.status {
	case "consumed":
		return nil, nil, recoveryConflict("recovery_review_consumed", "This review was already consumed by another control request.")
	case "superseded":
		return nil, nil, recoveryConflict("recovery_review_superseded", "A newer review superseded this one.")
	case "invalidated":
		return nil, nil, recoveryConflict("recovery_review_stale", "This review is no longer current; create a fresh review.")
	}
	stale := func() (*GoalOperationResult, *GraphAdmissionFailure, error) {
		if err := invalidateRecoveryLocked(ctx, j, reviewID, access); err != nil {
			return nil, nil, err
		}
		return nil, nil, recoveryConflict("recovery_review_stale", "The reviewed case changed; create a fresh review.")
	}
	if record.Binding.Epoch != e.recoveryEpoch || record.Review.ControlRevision != j.goal.ControlRevision ||
		record.Review.UncertainRun != j.goal.UncertainRun || !sameRecoveryBinding(j.goal, record.Binding) {
		return stale()
	}
	if change.ExpectedControl != j.goal.ControlRevision {
		return nil, nil, recoveryConflict("revision_conflict", "The goal control revision changed.")
	}
	if change.ReconciledRun != record.Review.UncertainRun {
		return nil, nil, fmt.Errorf("%w: reconciliation names a different interrupted run", ErrInvalid)
	}
	run, err := recoveryRunLocked(e.recovery.goalRuns(e.runs), e.requests, j.goal)
	if err != nil {
		return stale()
	}
	if err := recoveryPinsLocked(e.Intents, e.Policies, ctx, j.goal); err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return stale()
	}
	limits, blocked, err := recoveryOperationalLimitsLocked(e.now(), e.blockedOperationAdmissionLocked, j, run)
	if err != nil {
		return nil, nil, err
	}
	if len(limits) != 0 {
		return nil, nil, recoveryConflict(limits[0].Kind, "Continuation is unavailable: "+limits[0].Kind)
	}
	if !slices.Contains(record.Review.AllowedActions, "resume") {
		return nil, nil, recoveryConflict("recovery_effects_unconfirmed", "This review did not establish safe continuation.")
	}
	if err := e.reviewIdleLocked(run); err != nil {
		return nil, nil, err
	}
	fresh := goalRecoveryRecord{Review: GoalRecoveryReview{GoalID: j.goal.ID, UncertainRun: run.ID,
		OperationID: record.Review.OperationID, Confirmed: []GoalRecoveryFact{}, Unconfirmed: []GoalRecoveryLimit{}},
		Binding: goalRecoveryBinding{Intent: record.Binding.Intent, Result: record.Binding.Result,
			Runs: []goalRecoveryRun{}, Files: []goalRecoveryFile{}}}
	if err := inspectRecoveryRuns(j.goal.Spec.Template.Workspace, e.runs, e.quarantinedRunLocked, ctx, &fresh, recoverySourceIDsLocked(e.runs, e.descendantLocked, j, reviewID)); err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return stale()
	}
	if len(fresh.Review.Unconfirmed) != 0 || !reflect.DeepEqual(fresh.Binding.Runs, record.Binding.Runs) ||
		!reflect.DeepEqual(fresh.Binding.Files, record.Binding.Files) || record.Binding.Target == nil ||
		j.recoveryRootID != reviewID {
		return stale()
	}
	current, root, err := evidence.CaptureBound(ctx, j.goal.Spec.Template.Workspace, record.Binding.Target.Scope,
		filepath.Join(e.config.Directory, "evidence-manifests"))
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil || !j.recoveryRoot.Same(root) || !sameObservation(current, *record.Binding.Target) {
		return stale()
	}
	result := record.Binding.Result
	return &result, blocked, nil
}
