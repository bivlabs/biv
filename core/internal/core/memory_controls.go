package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/memory"
)

type MemoryControlAccess struct {
	User      bool
	Workspace bool
}

func (access MemoryControlAccess) allows(scope string) bool {
	switch scope {
	case "user":
		return access.User
	case "all":
		return access.User && access.Workspace
	case "", "workspace":
		return access.Workspace
	default:
		return false
	}
}

func (e *Engine) MemoryControl(ctx context.Context, key memory.ControlKey) (memory.ControlState, error) {
	if err := key.Validate(); err != nil {
		return memory.ControlState{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return memory.ControlState{}, err
	}
	head, _, err := memoryControlSessionLocked(e.runs, e.closed, key)
	if err != nil {
		return memory.ControlState{}, err
	}
	snapshot, err := e.Memory.Control(key)
	if err != nil {
		return memory.ControlState{}, err
	}
	state := snapshot.Receipt.ControlState
	state.MemoryScope = head.Request.MemoryScope
	return state, nil
}

func (e *Engine) ChangeMemoryControl(ctx context.Context, change memory.ControlChange, access MemoryControlAccess) (memory.ControlReceipt, error) {
	if err := change.Validate(); err != nil {
		return memory.ControlReceipt{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return memory.ControlReceipt{}, err
	}
	head, runs, err := memoryControlSessionLocked(e.runs, e.closed, change.ControlKey)
	if err != nil {
		return memory.ControlReceipt{}, err
	}
	if !access.allows(head.Request.MemoryScope) {
		return memory.ControlReceipt{}, ErrMemoryControlPermission
	}
	if prior, found, err := e.Memory.ControlReceipt(change); found || err != nil {
		if found && !access.allows(prior.MemoryScope) {
			return memory.ControlReceipt{}, ErrMemoryControlPermission
		}
		return prior, err
	}
	snapshot, err := e.Memory.Control(change.ControlKey)
	if err != nil {
		return memory.ControlReceipt{}, err
	}
	control := memory.ControlRecord{Version: 1, Change: change, MemoryScope: head.Request.MemoryScope,
		Cutoffs: snapshot.Cutoffs, Inputs: snapshot.Inputs}
	for _, run := range runs {
		run.journal.mu.Lock()
	}
	defer func() {
		for i := len(runs) - 1; i >= 0; i-- {
			runs[i].journal.mu.Unlock()
		}
	}()
	if change.Mode != memory.MemoryOn || snapshot.Receipt.Mode != memory.MemoryOn {
		goals := map[string]bool{}
		for _, active := range runs {
			run := active.journal.run
			control.Cutoffs = append(control.Cutoffs, memory.SourceCutoff{RunID: string(run.ID), Through: run.Sequence})
			control.Inputs = append(control.Inputs, excludedMemoryInput(run.Request))
			if run.Request.Goal != nil {
				goals[run.Request.Goal.ID] = true
			}
		}
		for id, goal := range e.goals {
			if goals[id] || string(goal.goal.Spec.Template.SessionID) == change.SessionID &&
				goal.goal.Spec.Template.Workspace == change.Workspace {
				for _, note := range goal.goal.Notes {
					control.Inputs = append(control.Inputs, excludedGoalNote(id, note))
				}
			}
		}
		if queue := e.queues[queueName(QueueKey{Workspace: change.Workspace, SessionID: SessionID(change.SessionID)})]; queue != nil {
			for _, item := range queue.items {
				switch item.State {
				case "waiting", "submitting", "admitted", "running":
					control.Inputs = append(control.Inputs, excludedMemoryInput(item.Request))
				}
			}
		}
	}
	compactControlSources(&control)
	return e.Memory.ApplyControl(ctx, control)
}

func memoryControlSessionLocked(activeRuns map[RunID]*activeRun, closed bool, key memory.ControlKey) (Run, []*activeRun, error) {
	if closed {
		return Run{}, nil, ErrClosed
	}
	var head Run
	roots := map[RunID]bool{}
	states := make(map[RunID]Run, len(activeRuns))
	for id, active := range activeRuns {
		run, _ := active.journal.state()
		states[id] = run
		if run.ParentRunID == "" && string(run.SessionID) == key.SessionID && run.Request.Workspace == key.Workspace {
			roots[id] = true
			if head.ID == "" || run.SessionIndex > head.SessionIndex {
				head = run
			}
		}
	}
	if head.ID == "" {
		return Run{}, nil, ErrNotFound
	}
	var ids []RunID
	for id, run := range states {
		if roots[id] || roots[run.RootRunID] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	runs := make([]*activeRun, 0, len(ids))
	for _, id := range ids {
		runs = append(runs, activeRuns[id])
	}
	return head, runs, nil
}

func excludedMemoryInput(request Request) memory.ExcludedInput {
	return memory.ExcludedInput{RequestID: request.RequestID,
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(request.Prompt)))}
}

func compactControlSources(control *memory.ControlRecord) {
	slices.SortFunc(control.Cutoffs, func(a, b memory.SourceCutoff) int {
		if a.RunID < b.RunID {
			return -1
		}
		if a.RunID > b.RunID {
			return 1
		}
		if a.Unknown != b.Unknown {
			if a.Unknown {
				return 1
			}
			return -1
		}
		if a.Through > b.Through {
			return -1
		}
		if a.Through < b.Through {
			return 1
		}
		return 0
	})
	control.Cutoffs = slices.CompactFunc(control.Cutoffs, func(a, b memory.SourceCutoff) bool {
		return a.RunID == b.RunID && a.Unknown == b.Unknown
	})
	slices.SortFunc(control.Inputs, func(a, b memory.ExcludedInput) int {
		if a.RequestID < b.RequestID || a.RequestID == b.RequestID && a.SHA256 < b.SHA256 {
			return -1
		}
		if a == b {
			return 0
		}
		return 1
	})
	control.Inputs = slices.Compact(control.Inputs)
}

var (
	ErrMemoryControlPermission = errors.New("memory control is not granted for this scope")
	ErrMemoryLearningDisabled  = errors.New("automatic memory learning is disabled for this conversation")
	ErrMemorySourceIneligible  = errors.New("a memory extraction source is excluded or its provenance is unknown")
)

func memoryControlKeyLocked(runs map[RunID]*activeRun, run Run) (memory.ControlKey, error) {
	if run.RootRunID != "" && run.RootRunID != run.ID {
		active := runs[run.RootRunID]
		if active == nil {
			return memory.ControlKey{}, ErrNotFound
		}
		run, _ = active.journal.state()
	}
	session := run.SessionID
	if session == "" {
		session = SessionID(run.ID)
	}
	return memory.ControlKey{Workspace: run.Request.Workspace, SessionID: string(session)}, nil
}

func memoryModeLocked(runs map[RunID]*activeRun, ledger memoryControls, run Run) (memory.ControlMode, error) {
	key, err := memoryControlKeyLocked(runs, run)
	if err != nil {
		return "", err
	}
	snapshot, err := ledger.Control(key)
	if err != nil {
		return "", err
	}
	return snapshot.Receipt.Mode, nil
}

func admitMemoryModeLocked(runs map[RunID]*activeRun, ledger memoryControls, request *Request, origin *taskOrigin) error {
	if origin != nil {
		mode, err := memoryModeLocked(runs, ledger, origin.parent)
		if err != nil {
			return err
		}
		if mode != memory.MemoryOn {
			request.AllowMemoryWrite = false
		}
		request.MemoryMode = ""
	}
	if origin == nil && request.Goal != nil {
		return parseMemoryControlRequest(request)
	}
	if err := parseMemoryControlRequest(request); err != nil {
		return err
	}
	if origin == nil && request.SessionID == "" && request.MemoryMode == "" && request.Fork != nil {
		if active := runs[request.Fork.RunID]; active != nil {
			parent, _ := active.journal.state()
			mode, err := memoryModeLocked(runs, ledger, parent)
			if err != nil {
				return err
			}
			if mode != memory.MemoryOn && request.AllowMemoryWrite {
				return fmt.Errorf("%w: the originating memory policy does not permit model memory writes", ErrInvalid)
			}
		}
	}
	if origin != nil || request.SessionID == "" || request.MemoryExtraction != nil {
		return nil
	}
	snapshot, err := ledger.Control(memory.ControlKey{Workspace: request.Workspace, SessionID: string(request.SessionID)})
	if err != nil {
		return err
	}
	if request.MemoryMode != "" && request.MemoryMode != snapshot.Receipt.Mode {
		return fmt.Errorf("%w: change the conversation memory control before submitting a different mode", ErrConflict)
	}
	if snapshot.Receipt.Mode != memory.MemoryOn && request.AllowMemoryWrite {
		return fmt.Errorf("%w: the conversation does not permit model memory writes", ErrInvalid)
	}
	return nil
}

func (e *Engine) initializeMemoryControlLocked(run Run) error {
	if run.ParentRunID != "" || run.SessionIndex != 1 || run.Request.MemoryExtraction != nil {
		return nil
	}
	mode := run.Request.MemoryMode
	if run.Request.Goal != nil {
		inherited, err := goalMemoryModeLocked(e.goals, e.runs, e.Memory, run.Request)
		if err != nil {
			return err
		}
		if inherited != memory.MemoryOn {
			mode = inherited
		}
	}
	if mode == "" && run.Request.Fork != nil {
		if source := e.runs[run.Request.Fork.RunID]; source != nil {
			parent, _ := source.journal.state()
			inherited, err := memoryModeLocked(e.runs, e.Memory, parent)
			if err != nil {
				return err
			}
			if inherited != memory.MemoryOn {
				mode = inherited
			}
		}
	}
	if mode == "" {
		return nil
	}
	if mode != memory.MemoryOn && run.Request.AllowMemoryWrite && run.Request.Goal == nil {
		return fmt.Errorf("%w: the originating memory policy does not permit model memory writes", ErrInvalid)
	}
	key := memory.ControlKey{Workspace: run.Request.Workspace, SessionID: string(run.SessionID)}
	control := memory.ControlRecord{Version: 1, Change: memory.ControlChange{ControlKey: key,
		RequestID: run.Request.RequestID, Mode: mode}, MemoryScope: run.Request.MemoryScope}
	if mode != memory.MemoryOn {
		control.Inputs = []memory.ExcludedInput{excludedMemoryInput(run.Request)}
	}
	_, err := e.Memory.ApplyControl(e.ctx, control)
	return err
}

func goalMemoryModeLocked(goals map[string]*goalJournal, runs map[RunID]*activeRun, ledger memoryControls, request Request) (memory.ControlMode, error) {
	if request.Goal == nil {
		return memory.MemoryOn, nil
	}
	goal := goals[request.Goal.ID]
	if goal == nil {
		return memory.MemoryOff, nil
	}
	if request.SourceRunID != "" {
		if source := runs[request.SourceRunID]; source != nil {
			run, _ := source.journal.state()
			return memoryModeLocked(runs, ledger, run)
		}
		return memory.MemoryOff, nil
	}
	var previous Run
	for _, active := range runs {
		run, _ := active.journal.state()
		if run.ParentRunID == "" && run.Request.Goal != nil && run.Request.Goal.ID == goal.goal.ID &&
			run.Request.Goal.Purpose != memoryReflectionPurpose && (previous.ID == "" ||
			run.CreatedAt.After(previous.CreatedAt) || run.CreatedAt.Equal(previous.CreatedAt) && run.ID > previous.ID) {
			previous = run
		}
	}
	if previous.ID != "" {
		return memoryModeLocked(runs, ledger, previous)
	}
	if session := goal.goal.Spec.Template.SessionID; session != "" {
		snapshot, err := ledger.Control(memory.ControlKey{Workspace: request.Workspace, SessionID: string(session)})
		return snapshot.Receipt.Mode, err
	}
	mode := memory.MemoryOn
	for _, id := range goal.goal.Spec.SourceRuns {
		source := runs[id]
		if source == nil {
			return memory.MemoryOff, nil
		}
		run, _ := source.journal.state()
		inherited, err := memoryModeLocked(runs, ledger, run)
		if err != nil || inherited == memory.MemoryOff {
			return inherited, err
		}
		if inherited == memory.RecallOnly {
			mode = inherited
		}
	}
	return mode, nil
}

func excludedGoalNote(id string, note GoalNote) memory.ExcludedInput {
	return memory.ExcludedInput{RequestID: goals.Key("memory-note", id, fmt.Sprint(note.ControlRevision)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(note.Text)))}
}

func memoryNotePolicyLocked(goals map[string]*goalJournal, runs map[RunID]*activeRun, ledger memoryControls, id string, note GoalNote) (string, string, error) {
	goal := goals[id]
	if goal == nil {
		return "unknown", "goal_unavailable", nil
	}
	request := goal.goal.Spec.Template
	request.Goal = &GoalReference{ID: id}
	mode, err := goalMemoryModeLocked(goals, runs, ledger, request)
	if err != nil {
		return "", "", err
	}
	if mode != memory.MemoryOn {
		return "excluded", "control_disabled", nil
	}
	keys := map[memory.ControlKey]bool{}
	if request.SessionID != "" {
		keys[memory.ControlKey{Workspace: request.Workspace, SessionID: string(request.SessionID)}] = true
	}
	for _, active := range runs {
		run, _ := active.journal.state()
		if run.Request.Goal != nil && run.Request.Goal.ID == id {
			key, err := memoryControlKeyLocked(runs, run)
			if err != nil {
				return "", "", err
			}
			keys[key] = true
		}
	}
	for key := range keys {
		snapshot, err := ledger.Control(key)
		if err != nil {
			return "", "", err
		}
		if slices.Contains(snapshot.Inputs, excludedGoalNote(id, note)) {
			return "excluded", "control_disabled", nil
		}
	}
	return "eligible", "", nil
}

type OutdatedFile struct {
	Reason, Path string
}

func OutdatedFiles(ctx context.Context, e *Engine, entries []memory.Entry) map[memory.Key]OutdatedFile {
	quotes := map[memory.Key][]fileQuote{}
	e.mu.Lock()
	for _, entry := range entries {
		if !entry.Retracted && entry.Metadata.Typed() && !entry.Metadata.Bundled() {
			quotes[entry.Key] = fileQuotesLocked(e.runs, entry.Metadata)
		}
	}
	e.mu.Unlock()
	reads := map[quotedFile]quotedRead{}
	marks := map[memory.Key]OutdatedFile{}
	for _, entry := range entries {
		for _, quote := range quotes[entry.Key] {
			file := quotedFile{quote.workspace, quote.path, quote.pages}
			read, done := reads[file]
			if !done {
				read = file.read(ctx)
				reads[file] = read
			}
			if read.ok && strings.Contains(read.text, quote.quote) || memory.FileMarkKept(entry.Metadata, read.modified) {
				continue
			}
			reason := memory.OutdatedFileChanged
			if read.gone {
				reason = memory.OutdatedFileGone
			}
			if marks[entry.Key].Reason != memory.OutdatedFileGone {
				marks[entry.Key] = OutdatedFile{Reason: reason, Path: quote.path}
			}
		}
	}
	return marks
}

func outdatedFileEntries(ctx context.Context, e *Engine, related memory.RelatedSelection) []memory.Entry {
	marks := OutdatedFiles(ctx, e, related.Entries)
	if len(marks) == 0 {
		return related.Entries
	}
	entries := slices.Clone(related.Entries)
	for i, entry := range entries {
		if mark, ok := marks[entry.Key]; ok {
			entries[i].Outdated = mark.Reason
			related.Selection.Bytes += len(`,"outdated":""`) + len(mark.Reason)
		}
	}
	return entries
}

type KeepRequest struct {
	memory.Key
	RequestID        string
	ExpectedRevision uint64
}

func KeepPaired(ctx context.Context, e *Engine, r Run, b *control.Pairing, q KeepRequest) (memory.Entry, error) {
	if b == nil || r.Request.OwnerInput == nil || !runtools.ListInstruction(r.Request.Prompt) {
		return memory.Entry{}, control.ErrForbidden
	}
	if !safeID.MatchString(q.RequestID) {
		return memory.Entry{}, fmt.Errorf("%w: a keep names its request", ErrInvalid)
	}
	origin := memory.Origin{Kind: "owner"}
	if entry, done, err := e.Memory.Committed(origin, q.RequestID); err != nil || done {
		return entry, err
	}
	current, err := e.Memory.Get(q.Key)
	if err != nil {
		return memory.Entry{}, err
	}
	if current.Revision != q.ExpectedRevision {
		return memory.Entry{}, fmt.Errorf("%w: current revision is %d", ErrConflict, current.Revision)
	}
	history, err := e.Memory.History(q.Key)
	if err != nil {
		return memory.Entry{}, err
	}
	if _, newer := memory.NewerNote(history); !newer && OutdatedFiles(ctx, e, []memory.Entry{current})[q.Key].Reason == "" {
		return memory.Entry{}, fmt.Errorf("%w: only a note that looks out of date is kept", ErrConflict)
	}
	change, err := memory.KeepChange(current, history, e.now())
	if err != nil {
		return memory.Entry{}, err
	}
	change.RequestID = q.RequestID
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return memory.Entry{}, ErrClosed
	}
	if head, exists := sessionHeadLocked(e.runs, QueueKey{Workspace: r.Request.Workspace, SessionID: r.SessionID}); !exists || head.ID != r.ID {
		return memory.Entry{}, ErrConflict
	}
	var entry memory.Entry
	err = b.TaskCommit(ctx, r.Request.ClientID, r.Request.Workspace, func() error {
		var applied error
		entry, applied = e.Memory.Apply(ctx, change, origin)
		return applied
	})
	return entry, err
}
