package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/goals/progress"
)

func (e *Engine) StartGoals(socket string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	if !filepath.IsAbs(socket) || e.goalSocket != "" && e.goalSocket != socket {
		return fmt.Errorf("%w: one absolute serving socket is required", ErrInvalid)
	}
	e.goalSocket = socket
	for _, j := range e.goals {
		e.startGoalLocked(j)
	}
	return nil
}

func (e *Engine) startGoalLocked(j *goalJournal) {
	if e.closed || e.goalSocket == "" || j.worker || j.problem != "" || j.goal.State != GoalActive {
		return
	}
	if e.checkWorkspaceAvailableLocked(j.goal.Spec.Template.Workspace) != nil {
		return
	}
	var release func()
	var bindingErr error
	if _, binds := e.config.Credentials.(credentialBindings); binds && j.goal.Spec.Template.AuthBindingID == "" {
		bindingErr = fmt.Errorf("%w: historical goal has no account binding; admit an independent goal", ErrConflict)
	} else {
		_, release, bindingErr = e.acquireAuth(e.ctx, j.goal.Spec.Template)
	}
	if bindingErr != nil {
		if err := holdGoalLocked(j, bindingErr.Error(), false); err != nil {
			j.fail(err.Error())
		}
		return
	}
	j.worker = true
	e.workers.Add(1)
	go func() {
		defer e.workers.Done()
		if release != nil {
			defer release()
		}
		defer func() {
			e.mu.Lock()
			j.worker = false
			e.startGoalLocked(j)
			e.mu.Unlock()
		}()
		e.driveGoal(j)
	}()
}

func holdGoalLocked(j *goalJournal, reason string, incomplete bool) error {
	return holdGoalStopLocked(j, reason, incomplete, "")
}

func holdGoalStopLocked(j *goalJournal, reason string, incomplete bool, stop string) error {
	next, err := j.snapshot()
	if err != nil {
		return err
	}
	if next.State != GoalActive {
		return nil
	}
	next.State, next.Reason = GoalHeld, reason
	if incomplete {
		next.State = GoalIncomplete
	}
	if stop != "" {
		progress := GoalProgress{}
		if next.Progress != nil {
			progress = *next.Progress
		}
		progress.Stop = stop
		next.Progress = &progress
	}
	_, err = j.append(GoalEvent{Kind: "held", Goal: &next})
	return err
}

func (e *Engine) driveGoal(j *goalJournal) {
	for {
		e.mu.Lock()
		if e.closed || j.problem != "" || j.goal.State != GoalActive {
			e.mu.Unlock()
			return
		}
		if err := recoverGoalCompletionLocked(e.recovery.goalRuns(e.runs), e.quarantinedRunLocked, j); err != nil {
			if holdErr := holdGoalLocked(j, err.Error(), false); holdErr != nil {
				j.fail(holdErr.Error())
			}
			e.mu.Unlock()
			return
		}
		reconcileMemory := j.goal.Completion != nil && j.goal.Operation != nil &&
			(j.goal.Operation.Kind == "remember" || j.goal.Operation.Kind == "reflect" &&
				e.runs[RunID(goals.Key("run", j.goal.ID, j.goal.Operation.RequestID))] != nil)
		if (!time.Now().Before(j.goal.Limits.Deadline) || !j.goal.usableRoute()) && !reconcileMemory {
			var err error
			if j.goal.Completion != nil {
				err = continueGoalCompletionLocked(e.recovery.goalRuns(e.runs), e.goalAcceptanceTargetLocked, j, "goal deadline or assigned route does not permit more work")
			} else {
				err = holdGoalLocked(j, "goal deadline or assigned route does not permit progress", true)
			}
			if err != nil {
				j.fail(err.Error())
			}
			e.mu.Unlock()
			return
		}
		goal, err := j.snapshot()
		if err != nil {
			j.fail(err.Error())
			e.mu.Unlock()
			return
		}
		if goal.Operation == nil {
			latest, readErr := e.Intents.Get(e.ctx, goal.Spec.Template.Workspace, goal.Intent.Change.ID, 0)
			if readErr == nil && latest.Reference() != goal.Intent.Reference() {
				readErr = fmt.Errorf("%w: intent changed; operator re-pin required", ErrConflict)
			}
			if readErr != nil {
				if err := holdGoalLocked(j, readErr.Error(), false); err != nil {
					j.fail(err.Error())
				}
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
			if !e.decideGoal(j) {
				return
			}
			continue
		}
		e.mu.Unlock()
		result, run, opErr := e.performGoalOperation(goal)
		e.mu.Lock()
		if e.closed || j.problem != "" {
			e.mu.Unlock()
			return
		}
		next, err := j.snapshot()
		if err == nil {
			if next.Operation == nil && (next.LastResult == nil || next.LastResult.OperationID != goal.Operation.ID) ||
				next.Operation != nil && next.Operation.ID != goal.Operation.ID {
				_, err = j.append(GoalEvent{Kind: "operation_result_discarded", Goal: &next, Result: &result})
				if err != nil {
					j.fail(err.Error())
				}
				e.mu.Unlock()
				continue
			}
			next.LastResult = &result
			auxiliary := goal.Operation.Kind == "reflect" || goal.Operation.Kind == "remember"
			var stop *PlanLimitStopError
			if errors.As(opErr, &stop) && run.ID == "" && !auxiliary && next.State == GoalActive {
				next.Reason, next.PlanWait, next.SlotWait = opErr.Error(), stop.Wait(), nil
				if _, err = j.append(GoalEvent{Kind: "plan_limit_wait", Goal: &next, Result: &result}); err != nil {
					j.fail(err.Error())
					e.mu.Unlock()
					return
				}
				changed := j.changed
				e.mu.Unlock()
				waitForPlanReset(e.ctx, e.now(), stop.Until, changed)
				continue
			}
			var unavailable *SlotUnavailableError
			if errors.As(opErr, &unavailable) && run.ID == "" && !auxiliary && next.State == GoalActive {
				next.Reason, next.PlanWait, next.SlotWait = opErr.Error(), nil, unavailable.Unavailable()
				if _, err = j.append(GoalEvent{Kind: "slot_unavailable_wait", Goal: &next, Result: &result}); err != nil {
					j.fail(err.Error())
					e.mu.Unlock()
					return
				}
				changed := j.changed
				e.mu.Unlock()
				e.routes.WaitForUsableSlot(e.ctx, e.Roster, next.SlotWait, changed)
				continue
			}
			next.PlanWait, next.SlotWait = nil, nil
			refused := len(result.Audit) != 0 && !auxiliary && next.State == GoalActive
			if opErr == nil || refused {
				next.Operation = nil
				if next.State == GoalActive && (strings.HasPrefix(next.Reason, ErrPlanLimitStop.Error()) ||
					strings.HasPrefix(next.Reason, ErrSlotUnavailable.Error())) {
					next.Reason = ""
				}
			}
			if goal.Operation.Kind == "reflect" && next.Memory != nil {
				next.Memory.ReflectionRunID = run.ID
				next.Memory.State = "proposed"
				if result.Outcome == "skipped" {
					next.Memory.State, next.Memory.Reason = "skipped", "limit"
					if result.Error != "" {
						next.Memory.Reason = result.Error
					}
				} else if opErr != nil || run.State != Completed {
					next.Memory.State = "failed"
					next.Memory.Reason = result.Error
					if next.Memory.Reason == "" {
						next.Memory.Reason = "reflection run ended " + string(run.State)
					}
				}
			}
			if run.State == Interrupted && next.ReconciledRun != run.ID && !auxiliary && !e.changedNothingLocked(run) {
				next.UncertainRun = run.ID
				opErr = fmt.Errorf("%w: reconcile interrupted run %s before resuming", ErrConflict, run.ID)
				next.Operation = goal.Operation
			}
			if opErr != nil && !refused && next.State == GoalActive && !auxiliary {
				next.State, next.Reason = GoalHeld, opErr.Error()
				if errors.Is(opErr, ErrGoalBudget) {
					next.State = GoalIncomplete
				}
			}
			if opErr != nil && auxiliary {
				next.Operation = nil
				if next.Memory != nil {
					next.Memory.State, next.Memory.Reason = "failed", opErr.Error()
				}
			}
			if next.State == GoalActive && run.ID != "" && !auxiliary {
				blocked, readErr := e.blockedOperationAdmissionLocked(j, run)
				if readErr != nil {
					j.fail(readErr.Error())
					e.mu.Unlock()
					return
				}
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
			_, err = j.append(GoalEvent{Kind: "operation_result", Goal: &next, Result: &result})
			if err == nil && auxiliary && next.Completion != nil &&
				(opErr != nil || goal.Operation.Kind == "reflect" && run.State != Completed) {
				err = continueGoalCompletionLocked(e.recovery.goalRuns(e.runs), e.goalAcceptanceTargetLocked, j, "optional memory reflection did not complete")
			}
		}
		if err != nil {
			j.fail(err.Error())
		}
		e.mu.Unlock()
	}
}

func waitForPlanReset(ctx context.Context, now time.Time, until *time.Time, changed <-chan struct{}) {
	timer := time.NewTimer(progress.PlanResetWait(until, now))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-changed:
	case <-ctx.Done():
	}
}

func (e *Engine) decideGoal(j *goalJournal) bool {
	e.mu.Lock()
	if e.closed || j.goal.State != GoalActive {
		e.mu.Unlock()
		return false
	}
	spend := GoalSpend{RequestID: goals.Key("decision", j.goal.ID, fmt.Sprint(j.goal.Sequence+1)), Resource: "decision"}
	_, err := j.append(GoalEvent{Kind: "reserved", Spend: &spend})
	if err != nil {
		var holdErr error
		if j.goal.Completion != nil {
			holdErr = continueGoalCompletionLocked(e.recovery.goalRuns(e.runs), e.goalAcceptanceTargetLocked, j, err.Error())
		} else {
			holdErr = holdGoalLocked(j, err.Error(), errors.Is(err, ErrGoalBudget))
		}
		if holdErr != nil {
			j.fail(holdErr.Error())
		}
		e.mu.Unlock()
		return false
	}
	goal, err := j.snapshot()
	if err != nil {
		j.fail(err.Error())
		e.mu.Unlock()
		return false
	}
	input, err := json.Marshal(GoalPolicyInput{Version: 1, CoreSocket: e.goalSocket, Goal: goal})
	if err != nil {
		j.fail(err.Error())
		e.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithDeadline(e.ctx, goal.Limits.Deadline)
	j.cancelDecision = cancel
	e.mu.Unlock()
	invocation, callErr := invokeGoalPolicy(e.config.goalPolicyIssuer(), e.Policies, e.config.PolicyRaceExitDelay, ctx, goal, input)
	cancel()
	var seen *goalCheckpointSeen
	if callErr == nil {
		seen = e.seeGoalCheckpoint(goal, invocation.Output)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	j.cancelDecision = nil
	if e.closed || j.problem != "" {
		return false
	}
	next, err := j.snapshot()
	if err != nil {
		j.fail(err.Error())
		return false
	}
	event := GoalEvent{Kind: "decision", Goal: &next, Invocation: &invocation}
	var completionFailure error
	switch {
	case next.Sequence != goal.Sequence || next.State != GoalActive:
		event.Kind = "decision_discarded"
	case callErr != nil:
		if next.Completion != nil {
			completionFailure = callErr
		} else {
			next.State, next.Reason = GoalHeld, callErr.Error()
		}
	default:
		var decision GoalDecision
		err = decodeRunTool(invocation.Output, &decision)
		if err == nil {
			var operation GoalOperation
			learningSkipped := false
			operation, err = normalizeGoalDecision(goal, decision)
			if err == nil && operation.Kind == "submit" {
				operation, err = prepareGoalBuildEvidenceLocked(e.goalEvidenceAnchorLocked, operation)
			}
			if err == nil && operation.Kind == "check" {
				operation, err = prepareGoalCheckLocked(e.recovery.goalRuns(e.runs), e.scopedGraphOfLocked, goal, operation)
			}
			if err == nil && operation.Kind == "reflect" {
				operation, err = e.prepareGoalReflectionLocked(goal, operation)
				if memoryLearningRestricted(err) {
					learningSkipped = true
					next.Operation, next.Checkpoint = nil, append(json.RawMessage(nil), decision.Checkpoint...)
					next.Memory = &GoalMemoryReport{State: "skipped", Reason: err.Error(),
						ReflectionOperationID: operation.ID, PolicySHA256: operation.PolicySHA}
					next.LastResult = &GoalOperationResult{OperationID: operation.ID, Kind: "reflect",
						Outcome: "skipped", Error: err.Error()}
					event.Result, event.Decision = next.LastResult, append(json.RawMessage(nil), invocation.Output...)
					if next.Completion != nil {
						completionFailure = err
					}
					err = nil
				}
			}
			if err == nil && decision.Repair && seen != nil {
				next.Progress, err = goalCheckpoint(goal, *seen)
			}
			if err == nil && !learningSkipped {
				next.Operation, next.Checkpoint = &operation, decision.Checkpoint
				if operation.Kind == "reflect" {
					next.Memory = &GoalMemoryReport{State: "planned", ReflectionOperationID: operation.ID, PolicySHA256: operation.PolicySHA}
				}
				if decision.Repair {
					next.Usage.Repairs++
				}
				event.Decision = append(json.RawMessage(nil), invocation.Output...)
			}
		}
		if err != nil {
			if next.Completion != nil {
				completionFailure = err
				if next.Memory == nil && (decision.Kind == "reflect" || decision.Kind == "remember") {
					next.Memory = &GoalMemoryReport{State: "planned"}
				}
				if next.Memory != nil {
					switch next.Memory.State {
					case "planned", "reflecting", "proposed":
						next.Memory.State, next.Memory.Reason = "failed", memoryOutcomeError(err)
					}
				}
			} else {
				next.State, next.Reason = GoalHeld, err.Error()
				if errors.Is(err, ErrGoalBudget) {
					next.State = GoalIncomplete
				}
			}
		}
	}
	if _, err := j.append(event); err != nil {
		j.fail(err.Error())
		return false
	}
	if completionFailure != nil {
		if err := continueGoalCompletionLocked(e.recovery.goalRuns(e.runs), e.goalAcceptanceTargetLocked, j, completionFailure.Error()); err != nil {
			j.fail(err.Error())
		}
		return false
	}
	return j.goal.State == GoalActive
}
