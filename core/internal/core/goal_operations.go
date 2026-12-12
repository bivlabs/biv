package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) performGoalOperation(goal Goal) (result GoalOperationResult, run Run, err error) {
	op := goal.Operation
	result = GoalOperationResult{OperationID: op.ID, Kind: op.Kind, Outcome: "succeeded"}
	defer func() {
		if err != nil {
			result.Outcome, result.Error = "failed", err.Error()
			if refusal := (*CompletionAuditError)(nil); errors.As(err, &refusal) {
				result.Audit = refusal.Findings
			}
		}
	}()
	e.mu.Lock()
	err = e.checkWorkspaceAvailableLocked(goal.Spec.Template.Workspace)
	e.mu.Unlock()
	if err != nil {
		return result, run, err
	}
	if op.Kind == "submit" || op.Kind == "reflect" || op.Kind == "check" {
		var request Request
		if op.Kind == "reflect" {
			var reflection GoalReflectOperation
			if err = decodeRunTool(op.Payload, &reflection); err != nil {
				return result, run, err
			}
			request = reflection.Request
		} else {
			if err = decodeRunTool(op.Payload, &request); err != nil {
				return result, run, err
			}
		}
		if op.Kind == "check" {
			e.mu.Lock()
			err = goalCheckSourceLocked(e.recovery.goalRuns(e.runs), e.scopedGraphOfLocked, goal, request)
			e.mu.Unlock()
			if err != nil {
				return result, run, err
			}
		}
		run, err = e.submit(e.ctx, request)
		if op.Kind == "reflect" && errors.Is(err, errAARLimit) {
			result.Outcome = "skipped"
			return result, run, nil
		}
		if op.Kind == "reflect" && memoryLearningRestricted(err) {
			result.Outcome, result.Error = "skipped", err.Error()
			return result, run, nil
		}
		if err != nil {
			return result, run, err
		}
		e.mu.Lock()
		j := e.goals[goal.ID]
		next, recordErr := j.snapshot()
		if recordErr == nil && next.Operation != nil && next.Operation.RunID != run.ID {
			next.Operation.RunID = run.ID
			if op.Kind == "reflect" && next.Memory != nil {
				next.Memory.State, next.Memory.ReflectionRunID = "reflecting", run.ID
			}
			_, recordErr = j.append(GoalEvent{Kind: "run_admitted", Goal: &next})
		}
		if recordErr != nil {
			if cancel := e.runs[run.ID].cancel; cancel != nil {
				cancel()
			}
			e.Processes.CancelRun(string(run.ID))
		}
		e.mu.Unlock()
		if recordErr != nil {
			return result, run, recordErr
		}
		run, err = e.waitGoalRun(run.ID)
		if err == nil && op.Kind == "reflect" && run.State == Failed {
			e.mu.Lock()
			reason, readErr := e.runs[run.ID].journal.memoryLearningSkip()
			e.mu.Unlock()
			if readErr != nil {
				return result, run, readErr
			}
			if reason != "" {
				result.Outcome, result.Error = "skipped", reason
				return result, run, nil
			}
		}
		if err == nil {
			result.Receipt, err = json.Marshal(struct {
				RunID    RunID  `json:"run_id"`
				Sequence uint64 `json:"sequence"`
				State    State  `json:"state"`
			}{run.ID, run.Sequence, run.State})
			if run.State != Completed {
				result.Outcome = string(run.State)
			} else if op.Kind == "check" {
				err = e.checkOutcome(run.ID, &result)
			}
		}
		return result, run, err
	}
	if op.Kind == "remember" {
		memoryProject(e, goal.Spec.Template.Workspace)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.goals[goal.ID]
	if e.closed {
		return result, run, ErrClosed
	}
	if j.goal.State != GoalActive || j.goal.Operation == nil || j.goal.Operation.ID != op.ID {
		return result, run, fmt.Errorf("%w: goal operation is no longer active", ErrConflict)
	}
	switch op.Kind {
	case "remember":
		var input GoalRememberOperation
		if err = decodeRunTool(op.Payload, &input); err == nil {
			result, err = e.rememberGoalLocked(j, input)
		}
	case "define":
		var definition GoalDefinitionOperation
		if err = decodeRunTool(op.Payload, &definition); err == nil {
			result.Receipt, err = defineGoalLocked(e.ctx, e.Intents, e.recovery.goalRuns(e.runs), j, definition)
		}
	case "review":
		var input GoalReviewOperation
		if err = decodeRunTool(op.Payload, &input); err != nil {
			break
		}
		if _, _, err = e.recovery.goalRuns(e.runs)(j.goal, input.RunID); err != nil {
			break
		}
		var event Event
		event, err = e.reviewLocked(e.ctx, input.RunID, ReviewRequest{RequestID: op.RequestID, Checks: input.Checks})
		if err == nil {
			result.Receipt, err = goalEventReceipt(event)
		}
	case "accept":
		var input GoalAcceptOperation
		if err = decodeRunTool(op.Payload, &input); err != nil {
			break
		}
		if _, err = e.goalAcceptanceTargetLocked(j.goal, input); err != nil {
			break
		}
		var event Event
		event, err = e.acceptLocked(e.ctx, input.RunID, AcceptanceRecord{RequestID: op.RequestID,
			ReviewSequence: input.ReviewSequence, Source: "goal_policy", HumanIdentity: "unverified",
			GoalID: goal.ID, PolicySHA256: op.PolicySHA, ComparisonRunID: input.ComparisonRunID})
		if err == nil {
			result.Receipt, err = goalEventReceipt(event)
			if err == nil && input.ContinueToFinish {
				err = recordGoalCompletionLocked(j, event, result)
			}
		}
	case "finish":
		var input GoalFinishOperation
		if err = decodeRunTool(op.Payload, &input); err == nil {
			err = finishGoalLocked(e.recovery.goalRuns(e.runs), e.goalAcceptanceTargetLocked, j, input)
			if err == nil {
				result.Receipt = append(json.RawMessage(nil), op.Payload...)
			}
		}
	case "hold":
		var input GoalHoldOperation
		if err = decodeRunTool(op.Payload, &input); err == nil {
			err = holdGoalStopLocked(j, input.Reason, input.Incomplete, input.Code)
		}
	default:
		err = fmt.Errorf("%w: unknown frozen goal operation", ErrInvalid)
	}
	return result, run, err
}

func (e *Engine) waitGoalRun(id RunID) (Run, error) {
	for {
		e.mu.Lock()
		active := e.runs[id]
		if active == nil {
			err := ErrNotFound
			if e.quarantinedRunLocked(id) {
				err = ErrQuarantined
			}
			e.mu.Unlock()
			return Run{}, err
		}
		run, changed := active.journal.state()
		if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
			e.mu.Unlock()
			return Run{}, err
		}
		waiting := run.State == Running
		if !waiting {
			for _, active := range e.runs {
				child, childChanged := active.journal.state()
				if child.State == Running && e.descendantLocked(child.ID, id) {
					waiting, changed = true, childChanged
					break
				}
			}
		}
		e.mu.Unlock()
		if !waiting {
			return run, nil
		}
		select {
		case <-e.ctx.Done():
			return run, e.ctx.Err()
		case <-changed:
		}
	}
}

type goalRunLookup func(Goal, RunID) (Run, *journal, error)

func (state *recoveryState) goalRuns(runs map[RunID]*activeRun) goalRunLookup {
	return func(goal Goal, id RunID) (Run, *journal, error) {
		if err := state.workspaceAvailable(goal.Spec.Template.Workspace); err != nil {
			return Run{}, nil, err
		}
		active := runs[id]
		if active == nil {
			if id != "" && state.runs[id] {
				return Run{}, nil, ErrQuarantined
			}
			return Run{}, nil, ErrNotFound
		}
		run, _ := active.journal.state()
		if run.Request.Goal == nil || run.Request.Goal.ID != goal.ID ||
			run.Request.Intent == nil || *run.Request.Intent != goal.Intent.Reference() {
			return Run{}, nil, fmt.Errorf("%w: run does not belong to the goal's current intent", ErrConflict)
		}
		return run, active.journal, nil
	}
}

func goalEventReceipt(event Event) (json.RawMessage, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	return json.Marshal(GoalReceiptReference{RunID: event.RunID, Sequence: event.Sequence,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
}

func defineGoalLocked(ctx context.Context, intentsStore *intents.Store, owned goalRunLookup, j *goalJournal, input GoalDefinitionOperation) (json.RawMessage, error) {
	original, err := intents.ParseDocument(j.goal.Intent.Change.Document)
	if err != nil {
		return nil, err
	}
	proposed, err := intents.ParseDocument(input.Change.Document)
	if err != nil {
		return nil, err
	}
	if original.Definition != nil || proposed.Definition == nil ||
		input.Change.ID != j.goal.Intent.Change.ID || input.Change.ExpectedRevision != j.goal.Intent.Revision ||
		input.Change.Workspace != j.goal.Spec.Template.Workspace {
		return nil, fmt.Errorf("%w: policy may derive a missing definition only", ErrConflict)
	}
	var before, after map[string]json.RawMessage
	if err := json.Unmarshal(j.goal.Intent.Change.Document, &before); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(input.Change.Document, &after); err != nil {
		return nil, err
	}
	delete(before, "definition")
	delete(after, "definition")
	if !reflect.DeepEqual(before, after) {
		return nil, fmt.Errorf("%w: deriving a definition cannot change original or extension members", ErrConflict)
	}
	run, sourceJournal, err := owned(j.goal, input.Source.RunID)
	if err != nil {
		return nil, err
	}
	if run.State != Completed || input.Source.Sequence == 0 || input.Source.Sequence > run.Sequence {
		return nil, fmt.Errorf("%w: definition source is not completed", ErrConflict)
	}
	sourceJournal.mu.Lock()
	source, err := sourceJournal.eventLocked(input.Source.Sequence)
	sourceJournal.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ref, err := goalEventReceipt(source)
	if err != nil {
		return nil, err
	}
	var expected GoalReceiptReference
	if err := json.Unmarshal(ref, &expected); err != nil {
		return nil, err
	}
	if expected != input.Source || source.Kind != "message" ||
		source.Message == nil || source.Message.Role != provider.Assistant {
		return nil, fmt.Errorf("%w: definition needs its original assistant event", ErrConflict)
	}
	record, err := intentsStore.Apply(ctx, input.Change)
	if err != nil {
		return nil, err
	}
	next, err := j.snapshot()
	if err != nil {
		return nil, err
	}
	next.Intent = record
	receipt, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	next.LastResult = &GoalOperationResult{OperationID: next.Operation.ID, Kind: "define",
		Outcome: "succeeded", Receipt: receipt}
	next.Operation = nil
	_, err = j.append(GoalEvent{Kind: "defined", Goal: &next, Result: next.LastResult})
	return receipt, err
}
