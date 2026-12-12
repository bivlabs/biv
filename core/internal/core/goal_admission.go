package core

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func parseGoalReferences(request *Request) error {
	if ref := request.Goal; ref != nil {
		if !safeID.MatchString(ref.ID) || !safeID.MatchString(ref.OperationID) ||
			ref.Purpose != "" && ref.Purpose != memoryReflectionPurpose && ref.Purpose != goalCheckPurpose ||
			(ref.Purpose == goalCheckPurpose) != (ref.CheckOf != "") ||
			ref.CheckOf != "" && !safeID.MatchString(string(ref.CheckOf)) {
			return fmt.Errorf("%w: invalid goal lineage", ErrInvalid)
		}
		copy := *ref
		request.Goal = &copy
	}
	if err := validGoalChecks(request.Checks, request.Goal != nil && request.Goal.Purpose == goalCheckPurpose); err != nil {
		return err
	}
	if request.Checks != nil {
		checks := make([]GoalCheckCommand, len(request.Checks))
		for i, check := range request.Checks {
			checks[i] = GoalCheckCommand{Argv: slices.Clone(check.Argv), TimeoutSeconds: check.TimeoutSeconds}
		}
		request.Checks = checks
	}
	if ref := request.ReviewReference; ref != nil {
		if !safeID.MatchString(string(ref.RunID)) || ref.Sequence == 0 ||
			len(ref.TargetSHA256) != 64 || strings.Trim(ref.TargetSHA256, "0123456789abcdef") != "" {
			return fmt.Errorf("%w: invalid review reference", ErrInvalid)
		}
		copy := *ref
		request.ReviewReference = &copy
	}
	return nil
}

func reviewReferenceLocked(runs map[RunID]*activeRun, quarantined func(RunID) bool, request Request) error {
	ref := request.ReviewReference
	if ref == nil {
		return nil
	}
	active := runs[ref.RunID]
	if active == nil {
		if quarantined(ref.RunID) {
			return ErrQuarantined
		}
		return ErrNotFound
	}
	run, _ := active.journal.state()
	if run.Request.Workspace != request.Workspace || ref.Sequence > run.Sequence {
		return fmt.Errorf("%w: review reference is outside the workspace or journal", ErrConflict)
	}
	active.journal.mu.Lock()
	event, err := active.journal.eventLocked(ref.Sequence)
	active.journal.mu.Unlock()
	if err != nil {
		return err
	}
	if event.Kind != "review_created" || event.Review == nil ||
		!event.Review.Target.Complete || event.Review.Target.SHA256 != ref.TargetSHA256 {
		return fmt.Errorf("%w: review target does not match its receipt", ErrConflict)
	}
	return nil
}

func admitGoalRunLocked(ctx context.Context, intents *intents.Store, j *goalJournal, runs map[RunID]*activeRun, request Request, id RunID, origin *taskOrigin) error {
	ref := request.Goal
	if j == nil {
		return ErrGoalNotFound
	}
	goal := j.goal
	if goal.State != GoalActive || !goal.usableRoute() || !time.Now().Before(goal.Limits.Deadline) {
		return fmt.Errorf("%w: goal is not admitting work", ErrConflict)
	}
	slotRun := request.ModelSlot != "" && slices.Contains(goal.Spec.ModelSlots, request.ModelSlot) &&
		request.Auth == provider.OAuth && request.ModelChoice != nil
	if request.Intent == nil || *request.Intent != goal.Intent.Reference() ||
		request.Workspace != goal.Spec.Template.Workspace ||
		!slotRun && (request.Provider != goal.Spec.Template.Provider || request.Auth != goal.Spec.Template.Auth ||
			request.AuthBindingID != goal.Spec.Template.AuthBindingID ||
			request.Model != goal.Spec.Template.Model) ||
		request.AllowWrite && !goal.Grants.Write || request.AllowExec && !goal.Grants.Exec ||
		request.AllowMemoryWrite && !goal.Grants.MemoryWrite {
		return fmt.Errorf("%w: goal request changed intent, route or grants", ErrConflict)
	}
	latest, err := intents.Get(ctx, request.Workspace, request.Intent.ID, 0)
	if err != nil {
		return err
	}
	if latest.Reference() != goal.Intent.Reference() {
		return fmt.Errorf("%w: intent changed; operator re-pin required", ErrConflict)
	}
	if origin == nil {
		op := goal.Operation
		if op == nil || op.Kind != "submit" && op.Kind != "reflect" && op.Kind != "check" ||
			op.ID != ref.OperationID || op.RequestID != request.RequestID {
			return fmt.Errorf("%w: no frozen goal submission", ErrConflict)
		}
		var frozen Request
		if op.Kind == "reflect" {
			var reflection GoalReflectOperation
			if err := decodeRunTool(op.Payload, &reflection); err != nil {
				return err
			}
			if goal.Completion == nil && !reflection.AAR || !goal.Grants.MemoryWrite || goal.Spec.Template.MemoryScope == "" {
				return fmt.Errorf("%w: memory reflection grant is no longer available", ErrConflict)
			}
			frozen = reflection.Request
			if reflection.Request.ModelSlot != "" && reflection.Request.ModelSlot == request.ModelSlot {
				frozen.Provider, frozen.Auth, frozen.Model = request.Provider, request.Auth, request.Model
				frozen.Reasoning, frozen.AuthBindingID = request.Reasoning, ""
				frozen.ModelSlot, frozen.ModelChoice, frozen.AllowRouteChange = request.ModelSlot, request.ModelChoice, request.AllowRouteChange
			}
		} else {
			if err := decodeRunTool(op.Payload, &frozen); err != nil {
				return err
			}
		}
		if !sameAdmissionRequest(request, frozen) {
			return fmt.Errorf("%w: request differs from frozen goal operation", ErrConflict)
		}
		for _, active := range runs {
			run, _ := active.journal.state()
			if run.Request.Goal != nil && run.Request.Goal.ID == goal.ID {
				continue
			}
			if request.SessionID != "" && run.SessionID == request.SessionID && !goalSourceHistoryLocked(runs, goal, run) ||
				request.SourceRunID != "" && run.ID == request.SourceRunID && !slices.Contains(goal.Spec.SourceRuns, run.ID) ||
				request.ReviewReference != nil && run.ID == request.ReviewReference.RunID {
				return fmt.Errorf("%w: goal source, session and review must belong to this goal or its source runs", ErrConflict)
			}
		}
	} else if origin.parent.Request.Goal == nil || *origin.parent.Request.Goal != *ref {
		return fmt.Errorf("%w: child changed goal lineage", ErrConflict)
	}
	spend := GoalSpend{RequestID: goals.Key("admit", request.RequestID), Resource: "run",
		RunID: id, OperationID: ref.OperationID}
	if j.spends[spend.RequestID] != 0 {
		return nil
	}
	_, err = j.append(GoalEvent{Kind: "reserved", Spend: &spend})
	return err
}

func goalSourceRunsLocked(runs map[RunID]*activeRun, spec GoalSpec) error {
	for _, id := range spec.SourceRuns {
		active, ok := runs[id]
		if !ok {
			return fmt.Errorf("%w: goal source run %s", ErrNotFound, id)
		}
		run, _ := active.journal.state()
		if run.State == Running || run.Request.Workspace != spec.Template.Workspace ||
			spec.Template.SessionID != "" && run.SessionID != spec.Template.SessionID {
			return fmt.Errorf("%w: a goal source run must have ended in the goal's workspace and session", ErrInvalid)
		}
	}
	return nil
}

func goalSourceHistoryLocked(runs map[RunID]*activeRun, goal Goal, run Run) bool {
	for _, id := range goal.Spec.SourceRuns {
		if active, ok := runs[id]; ok {
			source, _ := active.journal.state()
			if source.SessionID == run.SessionID && run.SessionIndex <= source.SessionIndex {
				return true
			}
		}
	}
	return false
}

func (e *Engine) reserveGoalModelCall(run Run) error {
	if run.Request.Goal == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	j := e.goals[run.Request.Goal.ID]
	if j == nil {
		return ErrGoalNotFound
	}
	if !j.goal.usableRoute() {
		return fmt.Errorf("%w: goal route is not assigned", ErrConflict)
	}
	if j.goal.State != GoalActive || !time.Now().Before(j.goal.Limits.Deadline) {
		return fmt.Errorf("%w: goal is not accepting model work", ErrConflict)
	}
	active := e.runs[run.ID]
	if active == nil {
		return ErrNotFound
	}
	if active.ctx == nil || active.ctx.Err() != nil {
		return fmt.Errorf("%w: run is no longer accepting model work", ErrConflict)
	}
	spend := GoalSpend{RequestID: goals.Key("model", j.goal.ID, fmt.Sprint(j.goal.Sequence+1)),
		Resource: "model_call", RunID: run.ID, OperationID: run.Request.Goal.OperationID}
	_, err := j.append(GoalEvent{Kind: "reserved", Spend: &spend})
	return err
}

func (r runTools) goalEffect() error {
	if r.run.Request.Goal == nil {
		return nil
	}
	r.engine.mu.Lock()
	defer r.engine.mu.Unlock()
	return goalEffectLocked(r.engine.goals, r.engine.closed, r.engine.checkWorkspaceAvailableLocked, r.run)
}

func goalEffectLocked(goals map[string]*goalJournal, closed bool, available func(string) error, run Run) error {
	if err := available(run.Request.Workspace); err != nil {
		return err
	}
	if run.Request.Goal == nil {
		return nil
	}
	if closed {
		return ErrClosed
	}
	j := goals[run.Request.Goal.ID]
	if j == nil {
		return ErrGoalNotFound
	}
	if j.problem != "" {
		return fmt.Errorf("goal journal unavailable: %s", j.problem)
	}
	g := j.goal
	if g.State != GoalActive || !time.Now().Before(g.Limits.Deadline) ||
		run.Request.AllowWrite && !g.Grants.Write || run.Request.AllowExec && !g.Grants.Exec ||
		run.Request.AllowMemoryWrite && !g.Grants.MemoryWrite {
		return fmt.Errorf("%w: goal state, deadline or grants no longer permit this effect", ErrConflict)
	}
	return nil
}
