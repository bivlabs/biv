package core

import (
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/tools"
)

func (e *Engine) goalAcceptanceTargetLocked(goal Goal, input GoalAcceptOperation) (Run, error) {
	latest, err := e.Intents.Get(e.ctx, goal.Spec.Template.Workspace, goal.Intent.Change.ID, 0)
	if err != nil {
		return Run{}, err
	}
	if latest.Reference() != goal.Intent.Reference() {
		return Run{}, fmt.Errorf("%w: intent changed; operator re-pin required", ErrConflict)
	}
	run, source, err := e.recovery.goalRuns(e.runs)(goal, input.RunID)
	if err != nil {
		return Run{}, err
	}
	if run.State != Completed || run.Request.Mode != "work" || run.Request.Evidence == nil ||
		input.ReviewSequence == 0 || input.ReviewSequence > run.Sequence {
		return Run{}, fmt.Errorf("%w: acceptance requires a completed build and its review", ErrConflict)
	}
	source.mu.Lock()
	reviewEvent, err := source.eventLocked(input.ReviewSequence)
	source.mu.Unlock()
	if err != nil {
		return Run{}, err
	}
	review := reviewEvent.Review
	if reviewEvent.Kind != "review_created" || review == nil || !review.Target.Complete || len(review.Checks) == 0 {
		return Run{}, fmt.Errorf("%w: acceptance requires complete evidence and checks", ErrConflict)
	}
	for _, check := range review.Checks {
		r := check.Receipt
		if check.Binding != "same_observed_state" || r.Outcome != tools.CommandOutcomeExited ||
			r.ExitCode == nil || *r.ExitCode != 0 || r.OutputState != tools.CommandOutputComplete {
			return Run{}, fmt.Errorf("%w: every selected check must pass on the reviewed target", ErrConflict)
		}
	}
	comparison, _, err := e.recovery.goalRuns(e.runs)(goal, input.ComparisonRunID)
	if err != nil {
		return Run{}, err
	}
	ref := comparison.Request.ReviewReference
	if comparison.State != Completed || comparison.Request.Mode != "plan" ||
		comparison.Request.SourceRunID != run.ID || comparison.Request.SourceSequence < input.ReviewSequence ||
		ref == nil || ref.RunID != run.ID || ref.Sequence != input.ReviewSequence ||
		ref.TargetSHA256 != review.Target.SHA256 {
		return Run{}, fmt.Errorf("%w: closing comparison is not bound to this reviewed build", ErrConflict)
	}
	if err := e.completionAuditLocked(run, review); err != nil {
		return Run{}, err
	}
	if err := e.reviewIdleLocked(run); err != nil {
		return Run{}, err
	}
	current, err := captureWorkspace(e.ctx, e.config.Directory, run.Request, false)
	if err != nil {
		return Run{}, err
	}
	if !sameObservation(current, review.Target) {
		return Run{}, fmt.Errorf("%w: goal target changed after review", ErrConflict)
	}
	return run, nil
}

func finishGoalLocked(owned goalRunLookup, acceptTarget func(Goal, GoalAcceptOperation) (Run, error), j *goalJournal, input GoalFinishOperation) error {
	run, source, err := owned(j.goal, input.RunID)
	if err != nil {
		return err
	}
	if input.AcceptanceSequence == 0 || input.AcceptanceSequence > run.Sequence {
		return fmt.Errorf("%w: acceptance event does not exist", ErrInvalid)
	}
	source.mu.Lock()
	event, err := source.eventLocked(input.AcceptanceSequence)
	source.mu.Unlock()
	if err != nil {
		return err
	}
	a := event.Acceptance
	if event.Kind != "acceptance_recorded" || a == nil || a.Source != "goal_policy" ||
		a.GoalID != j.goal.ID || a.ComparisonRunID != input.ComparisonRunID {
		return fmt.Errorf("%w: completion needs this goal's policy acceptance receipt", ErrConflict)
	}
	if _, err := acceptTarget(j.goal, GoalAcceptOperation{RunID: input.RunID,
		ReviewSequence: a.ReviewSequence, ComparisonRunID: input.ComparisonRunID}); err != nil {
		return err
	}
	next, err := j.snapshot()
	if err != nil {
		return err
	}
	next.State, next.Reason = GoalComplete, ""
	if next.Memory == nil && input.MemoryState != "" {
		next.Memory = &GoalMemoryReport{State: "planned", PolicySHA256: j.goal.Policy.SHA256}
	}
	if next.Memory != nil {
		switch next.Memory.State {
		case "planned", "proposed":
			next.Memory.State = "skipped"
			next.Memory.Reason = "policy finished the accepted task without applying memory changes"
			if input.MemoryState != "" {
				next.Memory.State, next.Memory.Reason = input.MemoryState, input.MemoryReason
			}
		}
	}
	_, err = j.append(GoalEvent{Kind: "completed", Goal: &next})
	return err
}

type GoalCompletion struct {
	Finish       GoalFinishOperation `json:"finish"`
	PolicySHA256 string              `json:"policy_sha256"`
	Reason       string              `json:"reason,omitempty"`
}

func recordGoalCompletionLocked(j *goalJournal, event Event, result GoalOperationResult) error {
	next, err := j.snapshot()
	if err != nil {
		return err
	}
	a := event.Acceptance
	if a == nil || a.Source != "goal_policy" || a.GoalID != next.ID {
		return fmt.Errorf("%w: completion needs this goal's original policy acceptance", ErrConflict)
	}
	next.Completion = &GoalCompletion{Finish: GoalFinishOperation{RunID: event.RunID, AcceptanceSequence: event.Sequence, ComparisonRunID: a.ComparisonRunID},
		PolicySHA256: a.PolicySHA256}
	next.LastResult, next.Operation = &result, nil
	_, err = j.append(GoalEvent{Kind: "completion_ready", Goal: &next, Result: &result})
	return err
}

func recoverGoalCompletionLocked(owned goalRunLookup, quarantined func(RunID) bool, j *goalJournal) error {
	op := j.goal.Operation
	if j.goal.Completion != nil || op == nil || op.Kind != "accept" {
		return nil
	}
	var input GoalAcceptOperation
	if err := decodeRunTool(op.Payload, &input); err != nil {
		return err
	}
	if !input.ContinueToFinish {
		return nil
	}
	if quarantined(input.RunID) {
		return nil
	}
	_, source, err := owned(j.goal, input.RunID)
	if err != nil {
		return err
	}
	source.mu.Lock()
	event, found, err := source.receiptLocked("acceptance", op.RequestID)
	source.mu.Unlock()
	if err != nil {
		return err
	}
	if found {
		a := event.Acceptance
		if a.ReviewSequence != input.ReviewSequence || a.ComparisonRunID != input.ComparisonRunID ||
			a.GoalID != j.goal.ID || a.PolicySHA256 != op.PolicySHA || a.Source != "goal_policy" {
			return fmt.Errorf("%w: stored acceptance differs from its frozen operation", ErrConflict)
		}
		receipt, err := goalEventReceipt(event)
		if err != nil {
			return err
		}
		return recordGoalCompletionLocked(j, event, GoalOperationResult{OperationID: op.ID, Kind: "accept", Outcome: "succeeded", Receipt: receipt})
	}
	return nil
}

func continueGoalCompletionLocked(owned goalRunLookup, acceptTarget func(Goal, GoalAcceptOperation) (Run, error), j *goalJournal, reason string) error {
	if j.goal.State != GoalActive || j.goal.Completion == nil {
		return nil
	}
	next, err := j.snapshot()
	if err != nil {
		return err
	}
	if next.Completion.PolicySHA256 != next.Policy.SHA256 {
		return holdGoalLocked(j, "completion policy changed; explicit direction required", false)
	}
	next.Completion.Reason = reason
	if next.Memory != nil {
		switch next.Memory.State {
		case "planned", "reflecting", "proposed":
			next.Memory.State, next.Memory.Reason = "skipped", reason
		}
	}
	_, err = j.append(GoalEvent{Kind: "completion_continued", Goal: &next})
	if err != nil {
		return err
	}
	finish := next.Completion.Finish
	if err := finishGoalLocked(owned, acceptTarget, j, finish); err != nil {
		return holdGoalLocked(j, err.Error(), false)
	}
	receipt, err := json.Marshal(finish)
	if err != nil {
		return err
	}
	next, err = j.snapshot()
	if err != nil {
		return err
	}
	next.Operation = nil
	next.LastResult = &GoalOperationResult{OperationID: goals.Key("completion", next.ID, fmt.Sprint(finish.AcceptanceSequence)),
		Kind: "finish", Outcome: "succeeded", Receipt: receipt}
	_, err = j.append(GoalEvent{Kind: "completion_result", Goal: &next, Result: next.LastResult})
	return err
}
