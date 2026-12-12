package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/protocol"
)

func ThreadAttendance(id SessionID) protocol.Attendance {
	before, _, ok := strings.Cut(string(id), protocol.AttendanceSeparator)
	if ok && (before == string(protocol.Attended) || before == string(protocol.Unattended)) {
		return protocol.Attendance(before)
	}
	return ""
}

func admissionAttendance(runs map[RunID]*activeRun, q Request, origin *taskOrigin, admissions []workAdmission) (protocol.Attendance, error) {
	kind := ThreadAttendance(q.SessionID)
	if origin != nil {
		root := runs[taskRoot(origin.parent)]
		if root == nil {
			return "", ErrConflict
		}
		kind = journalAttendance(root)
	} else {
		if journalAttendance(runs[RunID(q.SessionID)]) != "" {
			return "", ErrConflict
		}
		hasMutation := len(admissions) != 0 && admissions[0].mutation != nil
		if hasMutation && admissions[0].mutation.Reservation != nil {
			kind = ThreadAttendance(admissions[0].mutation.Reservation.Session)
		}
		if !hasMutation && kind != "" || q.Fork != nil && kind == "" && journalAttendance(runs[q.Fork.RunID]) != "" {
			return "", ErrConflict
		}
	}
	if kind != "" && (q.ClientID == "" || q.IdentityDefault != "" || q.AllowMemoryWrite && q.OwnerInput == nil) {
		return "", ErrConflict
	}
	if kind != "" && q.OwnerInput != nil && (kind != protocol.Attended || q.Unattended || q.Loop.Version != 1 || origin != nil || len(admissions) == 0 || !admissions[0].pairing.Live(q.ClientID, q.Workspace)) {
		return "", ErrConflict
	}
	return kind, nil
}

func journalAttendance(active *activeRun) protocol.Attendance {
	if active == nil {
		return ""
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.run.Attendance
}

func pinnedTree(active *activeRun) bool {
	if active == nil || active.ctx == nil {
		return false
	}
	b := budgetFrom(active.ctx)
	return b != nil && b.pinned
}

func checkChildSlotSignIns(ctx context.Context, e *Engine, parent RunID, slots ...string) {
	if !slices.ContainsFunc(slots, func(s string) bool { return s != "" }) {
		return
	}
	e.mu.Lock()
	active := e.runs[parent]
	probe := active != nil && !pinnedTree(active)
	e.mu.Unlock()
	if probe {
		e.routes.CheckSlotSignIns(ctx, e.Roster, slots...)
	}
}

func requiresOwnerPairing(run Run) bool { return run.Attendance != "" }

type pairingKey struct{}

func WithPairing(ctx context.Context, b *control.Pairing) context.Context {
	return context.WithValue(ctx, pairingKey{}, b)
}

func runPaired(ctx context.Context, run Run) bool {
	b, _ := ctx.Value(pairingKey{}).(*control.Pairing)
	return run.ParentRunID == "" && run.Attendance == protocol.Attended && b.Live(run.Request.ClientID, run.Request.Workspace)
}

func (e *Engine) recordRunLocked(request Request, index int, origin *taskOrigin, admissions ...workAdmission) (*activeRun, Run, error) {
	if folderStopping(e, request, origin) {
		return nil, Run{}, ErrConflict
	}
	if err := validateLoopRequest(request, origin != nil); err != nil {
		return nil, Run{}, err
	}
	attendance, err := admissionAttendance(e.runs, request, origin, admissions)
	if err != nil {
		return nil, Run{}, err
	}
	if err := admitMemoryModeLocked(e.runs, e.Memory, &request, origin); err != nil {
		return nil, Run{}, err
	}
	if err := e.admitMemoryExtractionLocked(e.ctx, request); err != nil {
		return nil, Run{}, err
	}
	request.ExecutionPath = execenv.Clone(request.ExecutionPath)
	if err := parseAutoSkills(&request); err != nil {
		return nil, Run{}, err
	}
	if e.quarantinedRequestLocked(request.RequestID) {
		return nil, Run{}, ErrQuarantined
	}
	if err := e.checkWorkspaceAvailableLocked(request.Workspace); err != nil {
		return nil, Run{}, err
	}
	executionPath, err := e.executionPathLocked(request, origin)
	if err != nil {
		return nil, Run{}, err
	}
	if err := reviewReferenceLocked(e.runs, e.quarantinedRunLocked, request); err != nil {
		return nil, Run{}, err
	}
	if request.Browser != nil {
		copy := *request.Browser
		copy.Modes = append([]string(nil), copy.Modes...)
		request.Browser = &copy
	}
	if origin != nil {
		request.Intent = origin.parent.Request.Intent
	}
	if request.Intent != nil {
		copy := *request.Intent
		request.Intent = &copy
	}
	intent, err := e.intentRecord(request)
	if err != nil {
		return nil, Run{}, err
	}
	var entry *WorkspaceInspection
	if request.ObserveWorkspace || request.Loop.Version == 1 {
		observation, err := inspectWorkspace(e.ctx, request.Workspace)
		if err != nil {
			return nil, Run{}, err
		}
		entry = &observation
	}
	routeCtx := e.ctx
	if origin != nil && pinnedTree(e.runs[origin.parent.ID]) {
		routeCtx = e.runs[origin.parent.ID].ctx
	}
	if request.ModelChoice != nil && request.ModelChoice.Reason == routes.FableReason {
		if origin == nil || origin.pin == nil || origin.pin.Binding() != request.AuthBindingID {
			return nil, Run{}, fmt.Errorf("%w: subscription-only assignment lost its protected route", ErrConflict)
		}
		routeCtx = routes.WithRoute(routeCtx, request.Provider, request.Auth, origin.pin)
	}
	backend, err := e.routes.Backend(routeCtx, request.Provider, request.Auth)
	if err != nil {
		return nil, Run{}, err
	}
	request, releaseAuth, err := e.acquireAuth(routes.WithRoute(e.ctx, request.Provider, request.Auth, backend), request)
	if err != nil {
		return nil, Run{}, err
	}
	recorded := false
	defer func() {
		if !recorded && releaseAuth != nil {
			releaseAuth()
		}
	}()
	id := RunID(rand.Text())
	if request.Goal != nil {
		id = RunID(goals.Key("run", request.Goal.ID, request.RequestID))
		if e.quarantinedRunLocked(id) {
			return nil, Run{}, ErrQuarantined
		}
		if err := e.checkWorkspaceAvailableLocked(request.Workspace); err != nil {
			return nil, Run{}, err
		}
		if err := admitGoalRunLocked(e.ctx, e.Intents, e.goals[request.Goal.ID], e.runs, request, id, origin); err != nil {
			return nil, Run{}, err
		}
		copy := *request.Goal
		request.Goal = &copy
	}
	if request.ReviewReference != nil {
		copy := *request.ReviewReference
		request.ReviewReference = &copy
	}
	if err := damagedSessionLocked(e.recovery.sessions, request.SessionID); err != nil {
		return nil, Run{}, err
	}
	session := request.SessionID
	var mutation *MutationRecord
	if len(admissions) > 0 {
		mutation = admissions[0].mutation
	}
	if mutation != nil && mutation.Reservation != nil {
		session = mutation.Reservation.Session
	}
	if session == "" {
		session = SessionID(id)
	}
	base := e.ctx
	if len(admissions) != 0 && admissions[0].pairing != nil {
		base = WithPairing(base, admissions[0].pairing)
	}
	if len(admissions) != 0 && admissions[0].sources != nil {
		base = context.WithValue(base, workSourcesKey{}, maps.Clone(admissions[0].sources))
	}
	if origin != nil && request.SessionID != "" {
		index = sessionNextIndexLocked(e.runs, request.SessionID)
	}
	run := Run{ID: id, SessionID: session, SessionIndex: index, State: Running, Request: request, ExecutionPath: executionPath, CreatedAt: time.Now().UTC()}
	run.Attendance = attendance
	if mutation != nil && mutation.Reservation != nil {
		run.Name, run.Origin = mutation.Reservation.Name, mutation.Reservation.Origin
	}
	if request.Loop.Version == 1 {
		statuses, _ := e.Quota.Routing()
		stop := 0
		if request.ModelSlot != "" {
			slot, _, err := e.Roster.Slot(request.ModelSlot)
			if err != nil {
				return nil, Run{}, err
			}
			stop = slot.StopAt
		}
		now := e.now()
		var report *quota.Status
		for i := range statuses {
			s := &statuses[i]
			if request.Auth == provider.OAuth && s.Provider == string(request.Provider) && s.Auth == string(request.Auth) &&
				s.BindingID == request.AuthBindingID && (report == nil || s.ObservedAt.After(report.ObservedAt)) {
				report = s
			}
		}
		submitted := turnpolicy.HelperBudget{MaxTasks: request.MaxTasks, TaskTurns: request.TaskTurns}
		applied := turnpolicy.DelegationBudget(report, request.Model, now, stop, request.MaxTurns, submitted, "")
		if applied != submitted {
			run.SubmittedHelperBudget = &submitted
			run.Request.MaxTasks, run.Request.TaskTurns = applied.MaxTasks, applied.TaskTurns
		}
		scaled := turnpolicy.ScaledHelpers{
			SmallChange: turnpolicy.DelegationBudget(report, request.Model, now, stop, request.MaxTurns, submitted, looprules.SmallChange).MaxTasks,
			NewProduct:  turnpolicy.DelegationBudget(report, request.Model, now, stop, request.MaxTurns, submitted, looprules.NewProduct).MaxTasks}
		if scaled.SmallChange != applied.MaxTasks || scaled.NewProduct != applied.MaxTasks {
			run.ScaledHelpers = &scaled
		}
		cap := reportedResearchBudget(statuses, request, stop, now)
		if cap < request.Loop.Reads {
			run.RequestedReads = request.Loop.Reads
			run.Request.Loop.Reads = cap
			if mutation != nil {
				interactiveReadCap(&run.Request, cap)
			}
		}
	}
	if origin != nil {
		parent := origin.parent
		base = e.runs[parent.ID].ctx
		run.ParentRunID, run.RootRunID, run.TeamID, run.Depth = parent.ID, taskRoot(parent), origin.team, parent.Depth+1
		copy := origin.request
		run.TaskRequest = &copy
	}
	deadline := time.Now().Add(time.Duration(request.TimeoutSeconds()) * time.Second)
	if request.Goal != nil {
		if limit := e.goals[request.Goal.ID].goal.Limits.Deadline; limit.Before(deadline) {
			deadline = limit
		}
	}
	runCtx, cancel := context.WithDeadline(routes.WithRoute(base, request.Provider, request.Auth, backend), deadline)
	deadline, _ = runCtx.Deadline()
	deadline = deadline.UTC()
	run.DeadlineAt = &deadline
	if err := e.initializeMemoryControlLocked(run); err != nil {
		cancel()
		return nil, Run{}, err
	}
	j, err := openJournal(filepath.Join(e.config.Directory, "runs", string(id)+".jsonl"))
	if err != nil {
		cancel()
		return nil, Run{}, err
	}
	appendAdmission := func() error {
		record := func(language string) error {
			run.DisplayLanguage = language
			return j.append(Event{Kind: "state", Run: &run, Intent: intent, WorkspaceEntry: entry, Mutation: mutation})
		}
		if request.Loop.Version == 1 && e.config.AdmitLanguage != nil {
			return e.config.AdmitLanguage(runCtx, record)
		}
		return record("")
	}
	if len(admissions) != 0 && admissions[0].commit != nil {
		err = admissions[0].commit(appendAdmission)
	} else {
		err = appendAdmission()
	}
	if err != nil {
		cancel()
		return nil, Run{}, errors.Join(err, j.close())
	}
	active := &activeRun{journal: j, cancel: cancel, ctx: runCtx, releaseAuth: releaseAuth}
	if origin == nil && request.Loop.Version == 1 {
		tree, stop := context.WithCancelCause(runCtx)
		active.ctx = context.WithValue(tree, treeBudgetKey{}, &treeBudget{
			root: j, stop: stop, limit: request.MaxTurns, pinned: attendance != "" && request.AuthBindingID != "",
			serviceRetries: mutation != nil && request.MaxRetries == turnpolicy.MaxRetries,
		})
	}
	if p := e.config.ExtHooks; p != nil {
		if run.Request.Loop.Version == 1 {
			j.loadHooks = sync.OnceValues(func() ([]hooks.Hook, error) {
				scope := extensionScope(j, run)
				scope.Question = (runTools{engine: e, run: run}).questionTool
				return p.ResolveHooks(runCtx, e.config.Directory, scope)
			})
		} else if root := e.runs[run.RootRunID]; root != nil {
			j.loadHooks = root.journal.loadHooks
		}
	}
	j.cancelOnDeltaFailure = cancel
	registerRunLocked(e, id, request.RequestID, active)
	recorded = true
	close(e.runsChanged)
	e.runsChanged = make(chan struct{})
	snapshot, _ := j.state()
	return active, snapshot, nil
}

type treeBudgetKey struct{}

type treeBudget struct {
	root           *journal
	stop           context.CancelCauseFunc
	limit          int
	stopping       bool
	serviceRetries bool
	pinned         bool
}

func budgetFrom(ctx context.Context) *treeBudget {
	b, _ := ctx.Value(treeBudgetKey{}).(*treeBudget)
	return b
}

func debitRound(ctx context.Context, id RunID, turn int) error {
	b := budgetFrom(ctx)
	if b == nil {
		return nil
	}
	b.root.mu.Lock()
	defer b.root.mu.Unlock()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	used := b.root.index.recovery.rounds
	if b.limit > 0 && id != b.root.run.ID && used >= b.limit-1 {
		return ErrTurnLimit
	}
	debit, ok := turnpolicy.NextRound(string(id), turn, used, b.limit)
	if !ok {
		b.stop(ErrTurnLimit)
		return ErrTurnLimit
	}
	if _, err := b.root.appendLocked(Event{Kind: "round_debit", RoundDebit: &debit}); err != nil {
		b.stop(err)
		return err
	}
	return nil
}

func registerRunLocked(e *Engine, id RunID, requestID string, active *activeRun) {
	e.runs[id] = active
	e.requests[requestID] = id
	j := active.journal
	j.setCommitFeeds(e.config.Commits)
	j.markCommits(id, j.log.Count(), false)
}

func (e *Engine) launchRunLocked(active *activeRun) {
	e.workers.Add(1)
	go func() {
		defer e.workers.Done()
		defer active.cancel()
		defer active.releaseCredential()
		e.execute(active.ctx, active.journal)
	}()
}

type mutationKey struct{}

func WithMutation(ctx context.Context, m MutationRecord, commit func(context.Context, func() error) error) context.Context {
	return context.WithValue(ctx, mutationKey{}, &mutationPermit{ctx: ctx, record: m, commit: func(write func() error) error { return commit(ctx, write) }})
}

type mutationPermit struct {
	selection func(func() error) error
	typedText bool
	decision  *control.DecisionPermit
	ctx       context.Context
	record    MutationRecord
	commit    func(func() error) error
}

func permitFrom(ctx context.Context) *mutationPermit {
	p, _ := ctx.Value(mutationKey{}).(*mutationPermit)
	return p
}
func mutationFrom(ctx context.Context) *MutationRecord {
	if p := permitFrom(ctx); p != nil {
		return &p.record
	}
	return nil
}

func (p *mutationPermit) appendLocked(j *journal, event Event) (Event, error) {
	if d := event.ApprovalDecision; d != nil && IsProtectedApproval(d.ApprovalID) {
		if p == nil || p.decision == nil || j.run.DeadlineAt == nil {
			return Event{}, control.ErrForbidden
		}
		var stored Event
		err := p.decision.Commit(p.ctx, approvalSubject(j.run, *d), func() error {
			event.Mutation = &p.record
			var err error
			stored, err = j.appendLocked(event)
			return err
		})
		return stored, err
	}
	if requiresOwnerPairing(j.run) && event.Instruction != nil && event.Instruction.OwnerInput != nil {
		if p == nil || p.commit == nil || j.run.Request.Loop.Version != 1 || !runPaired(p.ctx, j.run) {
			return Event{}, ErrConflict
		}
	}
	if requiresOwnerPairing(j.run) && event.ApprovalDecision != nil && event.ApprovalDecision.Decision != "deny" {
		return Event{}, ErrConflict
	}
	if p == nil {
		return j.appendLocked(event)
	}
	event.Mutation = &p.record
	var stored Event
	if p.selection != nil && event.Answer != nil && selectionAnswer(*event.Answer, p.typedText) {
		q, err := j.eventLocked(event.Answer.RequestedSequence)
		if err != nil {
			return Event{}, err
		}
		if q.Question != nil && q.Computer == nil && q.Extension == nil && q.Hold == nil &&
			(len(j.index.loop.files) == 0 || j.index.loop.open[q.Question.ChoiceID]) {
			call := j.toolCallLocked(q.Sequence, q.Question.ToolCallID)
			var args struct{ Topic string }
			if call.Name == "ask_user" && json.Unmarshal(call.Arguments, &args) == nil && memory.ValidTypedName("decision", "decision-"+args.Topic) {
				err := p.selection(func() error {
					event.Owner = &OwnerMark{}
					var err error
					stored, err = j.appendLocked(event)
					return err
				})
				return stored, err
			}
		}
	}
	err := p.commit(func() error { var err error; stored, err = j.appendLocked(event); return err })
	return stored, err
}
