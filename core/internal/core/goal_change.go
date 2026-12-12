package core

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) ChangeGoal(ctx context.Context, id string, change GoalChange) (GoalEvent, error) {
	return e.ChangeGoalWithAccess(ctx, id, change, GoalRecoveryAccess{})
}

func (e *Engine) changeGoalLocked(ctx context.Context, id string, change GoalChange, access GoalRecoveryAccess) (GoalEvent, error) {
	if e.closed {
		return GoalEvent{}, ErrClosed
	}
	journal, exists := e.goals[id]
	if !exists {
		return GoalEvent{}, ErrGoalNotFound
	}
	if change.Action == "resume" && folderStopping(e, journal.goal.Spec.Template, nil) {
		return GoalEvent{}, ErrConflict
	}
	if sequence := journal.controls[change.RequestID]; sequence != 0 {
		original := journal.events[sequence-1]
		if !reflect.DeepEqual(*original.Change, change) {
			if original.Change.RecoveryReviewID != "" || change.RecoveryReviewID != "" {
				return GoalEvent{}, recoveryConflict("request_conflict", "This control request ID already names a different request.")
			}
			return GoalEvent{}, fmt.Errorf("%w: goal control request ID reused with different content", ErrConflict)
		}
		return cloneGoalEvent(original)
	}
	if change.Action != "stop" {
		if err := e.checkWorkspaceAvailableLocked(journal.goal.Spec.Template.Workspace); err != nil {
			return GoalEvent{}, err
		}
	}
	snapshot, err := journal.snapshot()
	if err != nil {
		return GoalEvent{}, err
	}
	var recovered *GoalOperationResult
	var blocked *GraphAdmissionFailure
	now := time.Now().UTC()
	if change.RecoveryReviewID != "" {
		recovered, blocked, err = e.prepareRecoveryControl(ctx, journal, change, access)
		if err != nil {
			return GoalEvent{}, err
		}
		now = e.now()
	}
	next, err := applyGoalControl(snapshot, change, now)
	if err != nil {
		return GoalEvent{}, err
	}
	if recovered != nil {
		next.Operation, next.LastResult = nil, recovered
		if blocked != nil {
			next.State, next.Reason = GoalHeld, blocked.stopError().Error()
			progress := GoalProgress{}
			if next.Progress != nil {
				progress = *next.Progress
			}
			progress.Stop = GoalStopNoProgress
			next.Progress = &progress
		}
	}
	if change.Limits != nil && !change.Limits.Deadline.Equal(snapshot.Limits.Deadline) {
		for _, active := range e.runs {
			run, _ := active.journal.state()
			if run.State == Running && run.Request.Goal != nil && run.Request.Goal.ID == id {
				return GoalEvent{}, fmt.Errorf("%w: deadline changes wait for admitted goal runs to end", ErrConflict)
			}
		}
	}
	if change.Intent != nil {
		for _, active := range e.runs {
			run, _ := active.journal.state()
			if run.State == Running && run.Request.Goal != nil && run.Request.Goal.ID == id {
				return GoalEvent{}, fmt.Errorf("%w: re-pin waits for the goal's admitted runs to end", ErrConflict)
			}
		}
		request := next.Spec.Template
		request.Intent = change.Intent
		record, err := e.intentRecord(request)
		if err != nil {
			return GoalEvent{}, err
		}
		next.Intent = *record
	}
	if change.Policy != nil {
		if _, err := e.Policies.Get(change.Policy.SHA256); err != nil {
			return GoalEvent{}, err
		}
	}
	var receipt GoalEvent
	appendControl := func() error {
		var appendErr error
		receipt, appendErr = journal.append(GoalEvent{Kind: "control", Goal: &next, Change: &change,
			Actor: "local_api", Human: "unverified"})
		return appendErr
	}
	if change.RecoveryReviewID != "" {
		err = access.commit(ctx, appendControl)
	} else {
		err = appendControl()
	}
	if err != nil {
		return GoalEvent{}, err
	}
	if journal.cancelDecision != nil {
		journal.cancelDecision()
	}
	if change.Action == "pause" || change.Action == "stop" {
		for id, active := range e.runs {
			run, _ := active.journal.state()
			if run.Request.Goal != nil && run.Request.Goal.ID == next.ID {
				if active.cancel != nil {
					active.cancel()
				}
				e.Processes.CancelRun(string(id))
			}
		}
	}
	e.startGoalLocked(journal)
	return cloneGoalEvent(receipt)
}

func applyGoalControl(goal Goal, change GoalChange, now time.Time) (Goal, error) {
	if !safeID.MatchString(change.RequestID) || change.ExpectedControl != goal.ControlRevision {
		return Goal{}, fmt.Errorf("%w: goal control revision changed", ErrConflict)
	}
	if goal.State == GoalComplete {
		return Goal{}, fmt.Errorf("%w: the goal is already complete", ErrConflict)
	}
	if len(change.Reason) > 4096 || !utf8.ValidString(change.Reason) || strings.ContainsRune(change.Reason, 0) {
		return Goal{}, fmt.Errorf("%w: invalid goal control reason", ErrInvalid)
	}
	if change.Action != "repin" && change.Intent != nil ||
		change.Action != "budget" && change.Limits != nil ||
		change.Action != "grants" && change.Grants != nil ||
		change.Action != "policy" && change.Policy != nil ||
		change.Action != "resume" && change.ReconciledRun != "" ||
		change.Action != "resume" && change.RecoveryReviewID != "" ||
		change.Action != "note" && change.OwnerInput != nil {
		return Goal{}, fmt.Errorf("%w: control payload differs from its action", ErrInvalid)
	}
	switch change.Action {
	case "pause":
		goal.State, goal.Reason = GoalPaused, change.Reason
	case "stop":
		goal.State, goal.Reason = GoalStopped, change.Reason
	case "resume":
		if goal.State == GoalActive {
			return Goal{}, fmt.Errorf("%w: goal is already active", ErrConflict)
		}
		if !goal.usableRoute() {
			return Goal{}, fmt.Errorf("%w: API-key work requires an exact-goal operator assignment", ErrConflict)
		}
		if !now.Before(goal.Limits.Deadline) && goal.Completion == nil {
			return Goal{}, ErrGoalBudget
		}
		if goal.UncertainRun != "" {
			if change.ReconciledRun != goal.UncertainRun || strings.TrimSpace(change.Reason) == "" {
				return Goal{}, fmt.Errorf("%w: reconcile the named interrupted run before resuming", ErrConflict)
			}
			goal.ReconciledRun, goal.UncertainRun = goal.UncertainRun, ""
		} else if change.ReconciledRun != "" {
			return Goal{}, fmt.Errorf("%w: no matching uncertain run", ErrInvalid)
		}
		if goal.Progress != nil && goal.Progress.Stop != "" {
			progress := *goal.Progress
			progress.Stop = ""
			goal.Progress = &progress
		}
		goal.State, goal.Reason = GoalActive, ""
	case "budget":
		if change.Limits == nil || change.Limits.Validate() != nil ||
			!change.Limits.Deadline.After(now) || change.Limits.Deadline.After(now.Add(30*24*time.Hour)) ||
			change.Limits.Runs < goal.Usage.Runs || change.Limits.ModelCalls < goal.Usage.ModelCalls ||
			change.Limits.Repairs < goal.Usage.Repairs || change.Limits.Decisions < goal.Usage.Decisions {
			return Goal{}, fmt.Errorf("%w: new limits cannot erase spent reservations", ErrInvalid)
		}
		goal.Limits = *change.Limits
	case "grants":
		if change.Grants == nil || change.Grants.MemoryWrite && goal.Spec.Template.MemoryScope == "" {
			return Goal{}, fmt.Errorf("%w: explicit grants and an admitted memory scope are required", ErrInvalid)
		}
		goal.Grants = *change.Grants
	case "assign":
		if goal.Spec.Template.Auth != provider.APIKey || strings.TrimSpace(change.Reason) == "" {
			return Goal{}, fmt.Errorf("%w: assignment requires the API-key route and an operator reason", ErrInvalid)
		}
		goal.AssignedAPI = true
	case "repin":
		if goal.State == GoalActive || change.Intent == nil || change.Intent.Validate() != nil ||
			change.Intent.ID != goal.Spec.Template.Intent.ID {
			return Goal{}, fmt.Errorf("%w: re-pin requires an inactive goal and the original intent ID", ErrInvalid)
		}
		goal.Checkpoint, goal.Operation, goal.LastResult = nil, nil, nil
		goal.Completion = nil
		goal.Memory = nil
		goal.Notes = nil
	case "note":
		if strings.TrimSpace(change.Reason) == "" || goal.State == GoalStopped || len(goal.Notes) >= MaxGoalNotes {
			return Goal{}, fmt.Errorf("%w: a note needs text, a goal that is not stopped and room for it", ErrInvalid)
		}
		if err := change.OwnerInput.validate(change.Reason); err != nil {
			return Goal{}, err
		}
		goal.Notes = append(goal.Notes[:len(goal.Notes):len(goal.Notes)],
			GoalNote{ControlRevision: goal.ControlRevision + 1, Text: change.Reason, Time: now,
				Owner: ownerMark(change.Reason, change.OwnerInput)})
	case "policy":
		if change.Policy == nil || change.Policy.Validate() != nil {
			return Goal{}, fmt.Errorf("%w: a pinned replacement policy is required", ErrInvalid)
		}
		goal.Policy = *change.Policy
		goal.Policy.Args = append([]string(nil), change.Policy.Args...)
	default:
		return Goal{}, fmt.Errorf("%w: unsupported goal control action", ErrInvalid)
	}
	goal.ControlRevision++
	return goal, nil
}
