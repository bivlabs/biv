package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/sessions"
)

func (e *Engine) Submit(ctx context.Context, request Request) (Run, error) {
	return e.SubmitWithWorkAccess(ctx, request, WorkAccess{})
}

func (e *Engine) SubmitWithWorkAccess(ctx context.Context, request Request, access WorkAccess) (Run, error) {
	if err := validateWorkDisposition(request); err != nil {
		return Run{}, err
	}
	if request.Goal != nil {
		return Run{}, fmt.Errorf("%w: goal lineage is assigned only by the goal dispatcher", ErrInvalid)
	}
	if request.Evidence != nil && request.Evidence.GraphPlan != nil {
		scope, err := evidence.Resolve(*request.Evidence, nil, nil, true)
		if err != nil {
			return Run{}, fmt.Errorf("%w: evidence plan: %w", ErrInvalid, err)
		}
		request.Evidence = &scope
	}
	return e.submit(ctx, request, access)
}

func (e *Engine) submit(ctx context.Context, request Request, authorities ...WorkAccess) (Run, error) {
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	access := WorkAccess{}
	if len(authorities) != 0 {
		access = authorities[0]
	}
	request.WorkDisposition = request.WorkDisposition.clone()
	grants, err := e.workAdmissionGrants(ctx, request, access)
	if err != nil {
		return Run{}, err
	}
	if request.Evidence != nil {
		scope, err := evidence.Normalize(*request.Evidence)
		if err != nil {
			return Run{}, fmt.Errorf("%w: evidence scope: %v", ErrInvalid, err)
		}
		request.Evidence = &scope
	}
	info, err := os.Stat(request.Workspace)
	if err != nil || !info.IsDir() {
		return Run{}, fmt.Errorf("%w: workspace must be an existing directory", ErrInvalid)
	}
	if err := refuseBroadWorkspace(request.Workspace); err != nil {
		return Run{}, err
	}
	for name := range request.TaskModelSlots {
		if _, found, err := e.Roster.Slot(name); err != nil {
			return Run{}, err
		} else if !found {
			return Run{}, fmt.Errorf("%w: task model slot %q is not set", ErrInvalid, name)
		}
	}
	e.routes.CheckSlotSignIns(ctx, e.Roster, request.ModelSlot)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	if e.closed {
		return Run{}, ErrClosed
	}
	if !workSourcesAllowed(e.workAdmissionSourceIDsLocked(request), grants) {
		return Run{}, ErrWorkSourcePermission
	}
	if e.quarantinedRequestLocked(request.RequestID) {
		return Run{}, ErrQuarantined
	}
	if id, ok := e.requests[request.RequestID]; ok {
		run, _ := e.runs[id].journal.state()
		original := run.Request
		if b := run.SubmittedHelperBudget; b != nil {
			original.MaxTasks, original.TaskTurns = b.MaxTasks, b.TaskTurns
		}
		if run.RequestedReads != 0 {
			original.Loop.Reads = run.RequestedReads
			if mutationFrom(ctx) != nil {
				interactiveReadCap(&original, run.RequestedReads)
			}
		}
		if !sameAdmissionRequest(original, request) {
			if err := workRequestConflict(run.Request, request); err != nil {
				return Run{}, err
			}
			return Run{}, fmt.Errorf("%w: request ID reused with different content", ErrConflict)
		}
		return run, nil
	}
	if err := e.admitWorkResumeLocked(request); err != nil {
		return Run{}, err
	}
	reflectionRoute := false
	if request.Goal != nil && request.Goal.Purpose == memoryReflectionPurpose {
		goal := e.goals[request.Goal.ID]
		if goal == nil || goal.goal.Operation == nil || goal.goal.Operation.Kind != "reflect" ||
			goal.goal.Operation.ID != request.Goal.OperationID {
			return Run{}, fmt.Errorf("%w: no frozen reflection operation", ErrConflict)
		}
		var reflection GoalReflectOperation
		if err := decodeRunTool(goal.goal.Operation.Payload, &reflection); err != nil {
			return Run{}, err
		}
		if !sameAdmissionRequest(request, reflection.Request) {
			return Run{}, fmt.Errorf("%w: request differs from frozen reflection", ErrConflict)
		}
		if reflection.Request.ModelSlot != "" {
			resolved, err := resolveReflectionRoute(e.Roster, e.Quota, e.resolveModelSlot, e.now, goal.goal, reflection)
			if err != nil {
				return Run{}, err
			}
			request, reflectionRoute = resolved, true
		}
	}
	if request.ModelSlot != "" && !reflectionRoute {
		request.Provider, request.Auth, request.Model, request.Reasoning = "", "", "", provider.Reasoning{}
		request.AuthBindingID, request.ModelChoice = "", nil
		resolved, err := e.resolveModelSlot(request, e.now())
		if err != nil {
			return Run{}, err
		}
		request = resolved
	}
	request.Reasoning.Effort = turnEffort(e, request)
	if err := e.checkWorkspaceAvailableLocked(request.Workspace); err != nil {
		return Run{}, err
	}
	if e.quarantinedRunLocked(request.SourceRunID) ||
		request.Fork != nil && e.quarantinedRunLocked(request.Fork.RunID) ||
		request.ReviewReference != nil && e.quarantinedRunLocked(request.ReviewReference.RunID) {
		return Run{}, ErrQuarantined
	}
	if _, err := e.resolveImages(ctx, request.Images); err != nil {
		return Run{}, err
	}
	if err := e.checkShellResults(request); err != nil {
		return Run{}, err
	}
	if request.Fork != nil {
		if request.SessionID != "" {
			return Run{}, fmt.Errorf("%w: fork requires a new session", ErrInvalid)
		}
		if err := request.Fork.Validate(); err != nil {
			return Run{}, err
		}
		copy := *request.Fork
		request.Fork = &copy
		source, ok := e.runs[request.Fork.RunID]
		if !ok {
			return Run{}, fmt.Errorf("%w: fork source run", ErrNotFound)
		}
		origin, _ := source.journal.state()
		if !request.AllowRouteChange && origin.Request.Import == nil {
			if err := e.inheritAuthBinding(&request, origin.Request); err != nil {
				return Run{}, err
			}
		}
	}
	index := 1
	if err := damagedSessionLocked(e.recovery.sessions, request.SessionID); err != nil {
		return Run{}, err
	}
	foundSession := request.SessionID == ""
	forkHistory := request.Fork != nil
	var latest *Run
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if request.SessionID != "" && run.SessionID == request.SessionID {
			if run.Request.Workspace != request.Workspace {
				return Run{}, fmt.Errorf("%w: session pins workspace, provider, auth mode and model", ErrConflict)
			}
			if latest == nil || run.SessionIndex > latest.SessionIndex {
				latest = &run
			}
			foundSession = true
			forkHistory = forkHistory || run.Request.Fork != nil
			index = max(index, run.SessionIndex+1)
			if run.State == Running || run.State == NeedsAnswer || e.hasRunningDescendantLocked(run.ID) {
				return Run{}, fmt.Errorf("%w: session or its descendants are still active", ErrConflict)
			}
		}
	}
	if !foundSession {
		return Run{}, fmt.Errorf("%w: session", ErrNotFound)
	}
	if latest != nil && !request.AllowRouteChange && latest.Request.Import == nil {
		if latest.Request.Provider != request.Provider || latest.Request.Auth != request.Auth ||
			latest.Request.Model != request.Model {
			return Run{}, fmt.Errorf("%w: session pins workspace, provider, auth mode and model", ErrConflict)
		}
		if err := e.inheritAuthBinding(&request, latest.Request); err != nil {
			return Run{}, err
		}
	}
	if latest != nil && request.Loop.Version == 1 && request.ModelSlot != "" && request.Provider == latest.Request.Provider &&
		request.Auth == latest.Request.Auth && latest.Request.Import == nil && latest.Request.AuthBindingID != "" {
		request.AuthBindingID = latest.Request.AuthBindingID
	}
	if forkHistory {
		events, err := historyEventsLocked(e.runs, &e.recovery, Run{SessionID: request.SessionID, SessionIndex: index, Request: request})
		if err != nil {
			return Run{}, err
		}
		if _, err := replayHistory(events, false); err != nil {
			return Run{}, err
		}
	}
	if request.SourceRunID != "" {
		source, ok := e.runs[request.SourceRunID]
		if !ok {
			return Run{}, fmt.Errorf("%w: source run", ErrNotFound)
		}
		origin, _ := source.journal.state()
		if origin.Request.Workspace != request.Workspace {
			return Run{}, fmt.Errorf("%w: source belongs to a different workspace", ErrConflict)
		}
		if request.SourceSequence == 0 || request.SourceSequence > origin.Sequence {
			return Run{}, fmt.Errorf("%w: source event does not exist", ErrInvalid)
		}
	}
	mutation := mutationFrom(ctx)
	admission := workAdmission{mutation: mutation}
	admission.pairing, _ = ctx.Value(pairingKey{}).(*control.Pairing)
	if mutation != nil {
		admission.commit = func(write func() error) error { return access.commit(ctx, write) }
		if origin := mutation.Reservation; origin != nil {
			if request.SessionID != "" || !safeID.MatchString(string(origin.Session)) || index != 1 {
				return Run{}, ErrInvalid
			}
			if err := damagedSessionLocked(e.recovery.sessions, origin.Session); err != nil {
				return Run{}, err
			}
			for _, r := range e.runs {
				state, _ := r.journal.state()
				if state.SessionID == origin.Session {
					return Run{}, ErrConflict
				}
			}
		}
	}
	if request.WorkDisposition.Version != 0 {
		admission.commit = func(write func() error) error { return access.commit(ctx, write) }
		admission.sources = grants
	}
	active, run, err := e.recordRunLocked(request, index, nil, admission)
	if err != nil {
		return Run{}, err
	}
	e.launchRunLocked(active)
	return run, nil
}

func broadWorkspace(workspace string) bool {
	if filepath.Clean(workspace) == string(filepath.Separator) {
		return true
	}
	real, err := filepath.EvalSymlinks(workspace)
	return err == nil && real == string(filepath.Separator)
}

func refuseBroadWorkspace(workspace string) error {
	if broadWorkspace(workspace) {
		return fmt.Errorf("%w: / cannot be the workspace of model work; choose a project folder", ErrWorkspaceTooBroad)
	}
	return nil
}

const (
	SessionImportMaxBytes    = sessions.ImportMaxBytes
	SessionImportMaxMessages = sessions.ImportMaxMessages
)

type SessionImport = sessions.Import

type SessionImportRequest struct {
	RequestID string
	ClientID  string
	Workspace string
	File      string
	Data      []byte
}

func (e *Engine) ImportSession(ctx context.Context, input SessionImportRequest) (Run, error) {
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	if !safeID.MatchString(input.RequestID) || !sessions.ValidLabelWorkspace(input.Workspace) || !sessions.ValidImportFile(input.File) {
		return Run{}, fmt.Errorf("%w: an import needs a request ID, an exact absolute workspace and a file name", ErrInvalid)
	}
	messages, note, err := parseSessionExport(input.Data)
	if err != nil {
		return Run{}, err
	}
	note.File = input.File
	if info, err := os.Stat(input.Workspace); err != nil || !info.IsDir() {
		return Run{}, fmt.Errorf("%w: workspace must be an existing directory", ErrInvalid)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Run{}, ErrClosed
	}
	if e.quarantinedRequestLocked(input.RequestID) {
		return Run{}, ErrQuarantined
	}
	if id, ok := e.requests[input.RequestID]; ok {
		run, _ := e.runs[id].journal.state()
		if run.Request.Import == nil || *run.Request.Import != note || run.Request.Workspace != input.Workspace ||
			run.State != Completed {
			return Run{}, fmt.Errorf("%w: request ID reused with different content", ErrConflict)
		}
		return run, nil
	}
	if err := e.checkWorkspaceAvailableLocked(input.Workspace); err != nil {
		return Run{}, err
	}
	id := RunID(rand.Text())
	run := Run{ID: id, SessionID: SessionID(id), SessionIndex: 1, State: Running, CreatedAt: time.Now().UTC(),
		Request: Request{RequestID: input.RequestID, ClientID: input.ClientID, Workspace: input.Workspace,
			Mode: "import", Import: &note}}
	_, err = e.Memory.ApplyControl(ctx, memory.ControlRecord{Version: 1,
		Change: memory.ControlChange{ControlKey: memory.ControlKey{Workspace: input.Workspace, SessionID: string(id)},
			RequestID: input.RequestID, Mode: memory.MemoryOn},
		Cutoffs: []memory.SourceCutoff{{RunID: string(id), Through: uint64(len(messages) + 2), Unknown: true}}})
	if err != nil {
		return Run{}, err
	}
	j, err := openJournal(filepath.Join(e.config.Directory, "runs", string(id)+".jsonl"))
	if err != nil {
		return Run{}, err
	}
	events := make([]Event, 0, len(messages)+2)
	events = append(events, Event{Kind: "state", Run: &run})
	for i := range messages {
		events = append(events, Event{Kind: "message", Message: &messages[i]})
	}
	done := run
	done.State = Completed
	events = append(events, Event{Kind: "state", Run: &done})
	for _, event := range events {
		if err := j.append(event); err != nil {
			registerRunLocked(e, id, input.RequestID, &activeRun{journal: j})
			return Run{}, err
		}
	}
	registerRunLocked(e, id, input.RequestID, &activeRun{journal: j})
	close(e.runsChanged)
	e.runsChanged = make(chan struct{})
	snapshot, _ := j.state()
	return snapshot, nil
}

var eventFields = sync.OnceValue(func() map[string]bool {
	fields := make(map[string]bool)
	kind := reflect.TypeFor[Event]()
	for i := range kind.NumField() {
		field := kind.Field(i)
		if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); field.IsExported() && name != "" && name != "-" {
			fields[name] = true
		}
	}
	return fields
})

func decodeImportHeader(line []byte, fields map[string]json.RawMessage) (sessions.ExportHeader, error) {
	for name := range fields {
		if !eventFields()[name] {
			return sessions.ExportHeader{}, fmt.Errorf("unknown field %q", name)
		}
	}
	var event Event
	if err := json.Unmarshal(line, &event); err != nil {
		return sessions.ExportHeader{}, fmt.Errorf("not an engine event: %v", err)
	}
	header := sessions.ExportHeader{Kind: event.Kind, RunID: event.RunID, Sequence: event.Sequence}
	if event.Run != nil {
		header.RecordID, header.SessionID = event.Run.ID, event.Run.SessionID
	}
	return header, nil
}

func parseSessionExport(data []byte) ([]provider.Message, SessionImport, error) {
	var history []historyRun
	note, err := sessions.ScanExport(data, decodeImportHeader, func(line sessions.ExportEvent) error {
		kept := Event{Kind: line.Kind, Message: line.Message}
		if line.Instruction != nil {
			var instruction Instruction
			if err := sessions.DecodeStrict(line.Instruction, &instruction); err != nil {
				return fmt.Errorf("instruction: %v", err)
			}
			kept.Instruction = &instruction
		}
		if line.Withdrawal != nil {
			var withdrawal InputWithdrawal
			if err := sessions.DecodeStrict(line.Withdrawal, &withdrawal); err != nil {
				return fmt.Errorf("withdrawal: %v", err)
			}
			kept.Withdrawal = &withdrawal
		}
		if len(history) == 0 || history[len(history)-1].run.ID != line.RunID {
			history = append(history, historyRun{run: Run{ID: line.RunID}})
		}
		last := &history[len(history)-1]
		last.events = append(last.events, kept)
		return nil
	})
	if err != nil {
		return nil, note, err
	}
	state, err := replayHistory(history, true)
	if err != nil {
		return nil, note, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return sessions.FinishImport(data, state.plain, note)
}
