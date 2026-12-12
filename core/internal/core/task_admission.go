package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func childMode(parent Request, task TaskRequest) string {
	if parent.Loop.Version == 1 {
		if task.AllowWrite || task.AllowMemoryWrite || task.AllowExec && !task.Investigation {
			return "work"
		}
		return "plan"
	}
	if task.Mode != "" {
		return task.Mode
	}
	return "plan"
}

func (e *Engine) Delegate(ctx context.Context, parentID RunID, task TaskRequest) (Run, error) {
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	checkChildSlotSignIns(ctx, e, parentID, task.ModelSlot)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Run{}, ErrClosed
	}
	parentActive, ok := e.runs[parentID]
	if !ok {
		if e.quarantinedRunLocked(parentID) {
			return Run{}, ErrQuarantined
		}
		return Run{}, ErrNotFound
	}
	parent, _ := parentActive.journal.state()
	if err := admitTaskLocked(e, parent, parentActive.journal, &task); err != nil {
		return Run{}, e.recordTaskAdmissionFailure(parentActive.journal, task, "request", err)
	}
	team := parent.TeamID
	if team == "" {
		team = string(taskRoot(parent))
	}
	if previous, found, err := e.previousTaskLocked(parent.ID, task, team); found || err != nil {
		if err != nil {
			return Run{}, e.recordTaskAdmissionFailure(parentActive.journal, task, "request", err)
		}
		return previous, err
	}
	origin := &taskOrigin{parent: parent, request: task, team: team}
	request, err := e.taskRequestLocked(origin)
	if err != nil {
		return Run{}, e.recordTaskAdmissionFailure(parentActive.journal, task, "request", err)
	}
	request, err = bindBuildEvidenceLocked(e.goalEvidenceAnchorLocked, request)
	if err != nil {
		return Run{}, e.recordTaskAdmissionFailure(parentActive.journal, task, "evidence", err)
	}
	if err := helperBudgetAndLendLocked(e, parent, &request, task); err != nil {
		return Run{}, e.recordTaskAdmissionFailure(parentActive.journal, task, "budget", err)
	}
	active, run, err := e.recordRunLocked(request, 1, origin)
	if err != nil {
		return Run{}, err
	}
	if err := parentActive.journal.append(Event{Kind: "task_spawned", TaskResult: &TaskResult{Run: run}}); err != nil {
		return Run{}, errors.Join(err, e.abandonPreparedLocked(active, err))
	}
	e.launchRunLocked(active)
	return run, nil
}

func (e *Engine) previousTaskLocked(parent RunID, task TaskRequest, team string) (Run, bool, error) {
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID != parent || run.TaskRequest == nil || run.TaskRequest.RequestID != task.RequestID {
			continue
		}
		if !reflect.DeepEqual(*run.TaskRequest, task) || run.TeamID != team {
			return Run{}, true, fmt.Errorf("%w: child request ID reused with different content or team", ErrConflict)
		}
		return run, true, nil
	}
	return Run{}, false, nil
}

func (e *Engine) goalLeadGrants(run Run) *GoalGrants {
	if run.Request.Goal == nil || run.Request.Mode != "plan" {
		return nil
	}
	goal, err := e.Goal(context.Background(), run.Request.Goal.ID)
	if err != nil {
		return nil
	}
	grants := goal.Grants
	grants.MemoryWrite = grants.MemoryWrite && goal.Spec.Template.AllowMemoryWrite
	return &grants
}

func (e *Engine) changedNothingLocked(run Run) bool {
	readOnly := func(r Run) bool { return !r.Request.AllowWrite && !r.Request.AllowExec && !r.Request.AllowMemoryWrite }
	if !readOnly(run) {
		return false
	}
	for _, active := range e.runs {
		if r, _ := active.journal.state(); r.RootRunID == run.ID && r.State == Interrupted && !readOnly(r) {
			return false
		}
	}
	return true
}

func sessionNextIndexLocked(runs map[RunID]*activeRun, session SessionID) int {
	next := 1
	for _, active := range runs {
		if run, _ := active.journal.state(); run.SessionID == session {
			next = max(next, run.SessionIndex+1)
		}
	}
	return next
}

func (e *Engine) taskRequestLocked(origin *taskOrigin) (Request, error) {
	parent, task := origin.parent, origin.request
	if err := goalEffectLocked(e.goals, e.closed, e.checkWorkspaceAvailableLocked, parent); err != nil {
		return Request{}, err
	}
	if parent.State != Running || e.runs[parent.ID].ctx.Err() != nil || parent.Request.MaxTasks == 0 || parent.Depth >= 3 {
		return Request{}, fmt.Errorf("%w: parent is not accepting delegated work", ErrConflict)
	}
	if !safeID.MatchString(task.RequestID) || strings.TrimSpace(task.Prompt) == "" || len(task.Prompt) > 1<<20 {
		return Request{}, fmt.Errorf("%w: invalid child request ID or prompt", ErrInvalid)
	}
	assigned := task.Role != "" || task.Context != "" || task.Instructions != ""
	if assigned && (!safeID.MatchString(task.Role) || strings.TrimSpace(task.Context) == "" ||
		strings.TrimSpace(task.Instructions) == "" || len(task.Context) > 32<<10 || len(task.Instructions) > 8<<10 ||
		!utf8.ValidString(task.Context) || !utf8.ValidString(task.Instructions) ||
		strings.ContainsRune(task.Context+task.Instructions, 0)) {
		return Request{}, fmt.Errorf("%w: assignment requires a bounded role, context and task instructions", ErrInvalid)
	}
	if task.MaxTurns < 0 || task.Timeout < 0 {
		return Request{}, fmt.Errorf("%w: negative child limits", ErrInvalid)
	}
	if task.Batch < 0 || task.Batch > 64 {
		return Request{}, fmt.Errorf("%w: batch is 0 to 64", ErrInvalid)
	}
	if task.MaxTurns == 0 && (parent.Request.MaxTurns != 0 || parent.Request.TaskTurns != 0) {
		return Request{}, fmt.Errorf("%w: a child sets explicit max_turns under a round limit or a shared turn pool", ErrInvalid)
	}
	childTimeout := task.Timeout
	if childTimeout == 0 {
		childTimeout = min(RunTimeoutDefault, parent.Request.TimeoutSeconds())
	}
	write, exec, memoryWrite := parent.Request.AllowWrite, parent.Request.AllowExec, parent.Request.AllowMemoryWrite
	lead := false
	var template Request
	if parent.Request.Goal != nil && parent.Request.Mode == "plan" {
		if journal, ok := e.goals[parent.Request.Goal.ID]; ok {
			grants := journal.goal.Grants
			write, exec, memoryWrite, lead = grants.Write, grants.Exec, grants.MemoryWrite, true
			template = journal.goal.Spec.Template
			memoryWrite = memoryWrite && template.AllowMemoryWrite
		}
	}
	if task.AllowWrite && !write || task.AllowExec && !exec || task.AllowMemoryWrite && !memoryWrite ||
		task.MaxTurns > parent.Request.TurnBound() ||
		parent.Request.MaxTokens != 0 && task.MaxTokens > parent.Request.MaxTokens ||
		childTimeout > parent.Request.TimeoutSeconds() || task.AllowDelegate && parent.Depth >= 2 {
		return Request{}, fmt.Errorf("%w: child cannot increase parent grants or limits", ErrInvalid)
	}
	mode := childMode(parent.Request, task)
	if parent.Request.Mode == "plan" && mode != "plan" && !lead {
		return Request{}, fmt.Errorf("%w: plan delegation remains plan", ErrInvalid)
	}
	request := parent.Request
	request.WorkDisposition = WorkDispositionRequest{}
	request.Loop = LoopRequest{}
	if b := budgetFrom(e.runs[parent.ID].ctx); b != nil && b.serviceRetries {
		request.MaxRetries = 0
	}
	if requiresOwnerPairing(parent) {
		request.Unattended = false
	}
	if parent.Request.Loop.Version == 1 {
		request.OwnerInput = nil
		if request.Instructions == turnpolicy.InteractiveInstructions {
			request.Instructions = ""
		}
	}
	request.RequestID = fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:task:"+string(parent.ID)+":"+task.RequestID)))
	request.SessionID, request.Compact = "", false
	request.SourceRunID, request.SourceSequence = "", 0
	request.ReuseReads, request.SourceContext, request.ReadShare = false, false, 0
	if request.AutoSkills != nil && request.AutoSkills.Tasks {
		request.AutoSkills = cloneAutoSkills(request.AutoSkills)
	} else {
		request.AutoSkills = nil
	}
	request.TaskModelSlots = nil
	request.ReviewReference = nil
	request.Fork = nil
	request.Reminder, request.Import = nil, nil
	request.MemoryGate = nil
	request.IdentityDefault = ""
	request.Evidence = nil
	request.Prompt, request.Mode = task.Prompt, mode
	if lead && mode == "work" {
		request.Instructions, request.Evidence = template.Instructions, template.Evidence
	}
	if assigned {
		data, err := json.Marshal(TaskAssignment{task.Role, task.Context, task.Instructions})
		if err != nil {
			return Request{}, err
		}
		request.Prompt += TaskAssignmentHeader + string(data)
		if request.MemoryScope != "" {
			query := task.Prompt
			if len(query) > 4096 {
				query = strings.ToValidUTF8(query[:4096], "")
			}
			request.MemoryQuery = strings.TrimSpace(query)
		}
	}
	if task.ContinueRunID != "" {
		active, ok := e.runs[task.ContinueRunID]
		if !ok {
			return Request{}, fmt.Errorf("%w: continued child", ErrNotFound)
		}
		child, _ := active.journal.state()
		owned := child.ParentRunID == parent.ID
		if earlier, ok := e.runs[child.ParentRunID]; ok && !owned && parent.SessionID != "" {
			turn, _ := earlier.journal.state()
			owned = turn.SessionID == parent.SessionID && turn.SessionIndex < parent.SessionIndex
		}
		if !owned || child.State == Running || e.hasRunningDescendantLocked(child.ID) ||
			sessionNextIndexLocked(e.runs, child.SessionID) != child.SessionIndex+1 {
			return Request{}, fmt.Errorf("%w: only an ended child of this run or of an earlier run of its session, at the head of its session, continues", ErrConflict)
		}
		request.SessionID = child.SessionID
		request.Provider, request.Auth, request.Model = child.Request.Provider, child.Request.Auth, child.Request.Model
		request.Reasoning, request.AuthBindingID = child.Request.Reasoning, child.Request.AuthBindingID
		request.ModelSlot, request.ModelChoice = child.Request.ModelSlot, child.Request.ModelChoice
	}
	if task.ModelSlot == "" && request.ModelChoice != nil && request.ModelChoice.Reason == routes.FableReason {
		return Request{}, &TaskSlotRefusal{Code: "route_pinned", Slot: request.ModelSlot,
			err: fmt.Errorf("%w: a subscription-only task needs a fresh slot selection", ErrConflict)}
	}
	if pinnedTree(e.runs[parent.ID]) && (task.ModelSlot != "" || request.ModelSlot != parent.Request.ModelSlot || request.Provider != parent.Request.Provider ||
		request.Auth != parent.Request.Auth || request.Model != parent.Request.Model || request.AuthBindingID != parent.Request.AuthBindingID) {
		return Request{}, &TaskSlotRefusal{Code: "route_pinned", Slot: task.ModelSlot, err: ErrConflict}
	}
	if request.Goal == nil {
		slot := task.ModelSlot
		if slot == "" && request.ModelSlot != parent.Request.ModelSlot {
			slot = request.ModelSlot
		}
		if _, listed := parent.Request.TaskModelSlots[slot]; slot != "" && !listed {
			return Request{}, &TaskSlotRefusal{Code: "slot_not_allowed", Slot: slot,
				Allowed: slices.Sorted(maps.Keys(parent.Request.TaskModelSlots)),
				err:     fmt.Errorf("%w: model slot %q is not one this run may hand tasks to", ErrConflict, slot)}
		}
	}
	if task.ModelSlot != "" {
		if request.Goal != nil {
			var slots []string
			if journal, ok := e.goals[request.Goal.ID]; ok {
				slots = journal.goal.Spec.ModelSlots
			}
			if !slices.Contains(slots, task.ModelSlot) {
				return Request{}, fmt.Errorf("%w: model slot %q is not one this goal may use", ErrConflict, task.ModelSlot)
			}
		}
		request.ModelSlot = task.ModelSlot
		resolved, pin, err := readyTaskRoute(e, parent.ID, &task, request)
		origin.pin = pin
		var stop *PlanLimitStopError
		if request.Goal == nil && errors.As(err, &stop) {
			return Request{}, &TaskSlotRefusal{Code: "plan_limit_stop", Slot: task.ModelSlot, Wait: stop.Wait(), err: err}
		}
		var unavailable *SlotUnavailableError
		if errors.As(err, &unavailable) {
			return Request{}, &TaskSlotRefusal{Code: "slot_unavailable", Slot: task.ModelSlot,
				Routes: slices.Clone(unavailable.Routes), err: err}
		}
		if err != nil {
			return Request{}, err
		}
		request = resolved
	}
	if err := e.checkBriefingLocked(parent, task.MemoryRecords); err != nil {
		return Request{}, err
	}
	request.AllowWrite, request.AllowExec = task.AllowWrite, task.AllowExec
	request.Investigation = task.Investigation
	request.AllowMemoryWrite = task.AllowMemoryWrite
	request.MaxTurns, request.Timeout = task.MaxTurns, childTimeout
	if task.MaxTokens != 0 {
		request.MaxTokens = task.MaxTokens
	}
	if !task.AllowDelegate {
		request.MaxTasks, request.TaskTurns = 0, 0
	}
	request, err := ParseRequest(request)
	if err == nil && parent.Request.Loop.Version == 1 && (request.AllowWrite || request.AllowExec) {
		j := e.runs[parent.ID].journal
		j.mu.Lock()
		defer j.mu.Unlock()
		grant := registry.ExecGrant
		if request.AllowWrite {
			grant = registry.WriteGrant
		}
		err = checkLoopLocked(j, grant)
	}
	return request, err
}

func (e *Engine) taskBudgetLocked(parent Run, requests []Request, tasks []TaskRequest) error {
	if err := e.taskReservationsLocked(parent, requests); err != nil {
		return err
	}
	rootID := taskRoot(parent)
	writers := 0
	for i, request := range requests {
		if (request.AllowWrite || request.AllowExec) && !tasks[i].OwnCopy {
			writers++
		}
	}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if writers > 0 && taskRoot(run) == rootID && run.ID != parent.ID && run.State == Running &&
			(run.Request.AllowWrite || run.Request.AllowExec) && !copiedRun(run) && !e.graphWaitingLocked(run.ID) &&
			!e.descendantLocked(parent.ID, run.ID) {
			return fmt.Errorf("%w: a shared-workspace writer is already active", ErrConflict)
		}
	}
	if writers > 1 {
		return fmt.Errorf("%w: launch shared-workspace writers sequentially", ErrConflict)
	}
	if writers > 0 {
		if e.graphProcessActiveLocked(rootID, "") {
			return fmt.Errorf("%w: a graph workspace process is still active", ErrConflict)
		}
		for id := range e.effects {
			run, _ := e.runs[id].journal.state()
			if taskRoot(run) == rootID {
				return fmt.Errorf("%w: a workspace mutation is already in flight", ErrConflict)
			}
		}
	}
	return nil
}

func (e *Engine) taskReservationsLocked(parent Run, requests []Request) error {
	if err := e.checkWorkspaceAvailableLocked(parent.Request.Workspace); err != nil {
		return err
	}
	rootID := taskRoot(parent)
	active := e.runs[rootID]
	root, _ := active.journal.state()
	if active.ctx != nil && budgetFrom(active.ctx) != nil && active.ctx.Err() != nil {
		return context.Cause(active.ctx)
	}
	if active.ctx != nil && budgetFrom(active.ctx) != nil && budgetFrom(active.ctx).stopping {
		return ErrConflict
	}
	if root.State != Running {
		return fmt.Errorf("%w: root run is terminal", ErrConflict)
	}
	if err := admitTurnEffect(e.config, active, root); err != nil {
		return err
	}
	if err := e.slotCapsLocked(parent, requests); err != nil {
		return err
	}
	count, turns := len(requests), 0
	for _, request := range requests {
		turns += request.MaxTurns
	}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID != "" && taskRoot(run) == rootID {
			count++
			turns += run.Request.MaxTurns
		}
	}
	if count > helperCapLocked(root, active.journal) || root.Request.TaskTurns != 0 && turns > root.Request.TaskTurns {
		return fmt.Errorf("%w: root descendant count or turn budget exhausted", ErrConflict)
	}
	return nil
}

func settleTreeLimit(ctx context.Context, e *Engine, run Run, err error) error {
	b := budgetFrom(ctx)
	if b == nil {
		return err
	}
	if run.Attendance == "unattended" && stoppedByPlan(err) {
		b.stop(err)
	}
	if run.ParentRunID != "" {
		return err
	}
	cause := context.Cause(ctx)
	if cause == nil && errors.Is(err, ErrTurnLimit) {
		b.stop(ErrTurnLimit)
		cause = context.Cause(ctx)
	}
	if !errors.Is(cause, ErrTurnLimit) && !errors.Is(cause, context.DeadlineExceeded) && !(run.Attendance == "unattended" && (cause != nil || err != nil)) {
		return err
	}
	e.mu.Lock()
	b.stopping = true
	e.cancelChildrenLocked(run.ID)
	var children []*journal
	for _, active := range e.runs {
		if child, _ := active.journal.state(); child.RootRunID == run.ID {
			children = append(children, active.journal)
		}
	}
	e.mu.Unlock()
	for _, child := range children {
		for {
			state, changed := child.state()
			if state.State != Running {
				break
			}
			<-changed
		}
	}
	if cause != nil {
		return cause
	}
	return err
}

func (e *Engine) abandonPreparedLocked(active *activeRun, cause error) error {
	defer active.releaseCredential()
	active.cancel()
	run, _ := active.journal.state()
	run.State, run.Error = Failed, "task admission failed before execution: "+cause.Error()
	run.Failure = &RunFailure{Category: "admission", Action: "revise_request", Outcome: "not_started", RetrySafe: true}
	return active.journal.append(Event{Kind: "state", Run: &run})
}

func (e *Engine) slotCapsLocked(parent Run, requests []Request) error {
	limits := parent.Request.TaskModelSlots
	counted := func(slot string) int { return e.runSlotTasksLocked(parent.ID, slot) }
	if goal := parent.Request.Goal; goal != nil {
		journal, ok := e.goals[goal.ID]
		if !ok {
			return nil
		}
		limits = journal.goal.Limits.SlotTasks
		counted = func(slot string) int { return e.goalSlotTasksLocked(goal.ID, slot) }
	}
	added := map[string]int{}
	for _, request := range requests {
		if request.ModelSlot != "" {
			added[request.ModelSlot]++
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(added)) {
		limit := limits[slot]
		if limit == 0 || counted(slot)+added[slot] <= limit {
			continue
		}
		if parent.Request.Goal != nil {
			return fmt.Errorf("%w: this goal may run at most %d tasks on model slot %q", ErrConflict, limit, slot)
		}
		return &TaskSlotRefusal{Code: "slot_task_limit", Slot: slot, Limit: limit,
			err: fmt.Errorf("%w: this run may hand at most %d tasks to model slot %q", ErrConflict, limit, slot)}
	}
	return nil
}

func (e *Engine) goalSlotTasksLocked(goalID, slot string) int {
	count := 0
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID != "" && run.Request.Goal != nil && run.Request.Goal.ID == goalID && run.Request.ModelSlot == slot {
			count++
		}
	}
	return count
}

func (e *Engine) runSlotTasksLocked(parent RunID, slot string) int {
	count := 0
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID == parent && run.Request.ModelSlot == slot {
			count++
		}
	}
	return count
}

type TaskSlotRefusal struct {
	Code    string         `json:"refused"`
	Slot    string         `json:"slot"`
	Allowed []string       `json:"allowed,omitempty"`
	Limit   int            `json:"limit,omitempty"`
	Wait    *PlanLimitWait `json:"plan_wait,omitempty"`
	Routes  []SlotRouteOff `json:"routes,omitempty"`
	err     error
}

func (e *TaskSlotRefusal) Error() string { return e.err.Error() }

func (e *TaskSlotRefusal) Unwrap() error { return e.err }
