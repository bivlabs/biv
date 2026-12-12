package core

import (
	"fmt"
	"sort"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

var ErrQuarantined = recordlog.ErrQuarantined

type recoveryState struct {
	problems   []recordlog.Problem
	workspaces map[string]bool
	runs       map[RunID]bool
	requests   map[string]bool
	opaque     bool
	sessions   map[SessionID]RunID
	registry   *releaseRegistry
}

func (r *recoveryState) initLocked() {
	if r.workspaces == nil {
		r.workspaces = make(map[string]bool)
		r.runs = make(map[RunID]bool)
		r.requests = make(map[string]bool)
		r.sessions = make(map[SessionID]RunID)
	}
}

func damagedSessionLocked(damage map[SessionID]RunID, session SessionID) error {
	if damaged, ok := damage[session]; ok && session != "" {
		return &RecoveryReleaseError{Code: "session_damaged",
			Message: fmt.Sprintf("the session holds damaged run %s, so its history cannot be rebuilt; start a new conversation", damaged)}
	}
	return nil
}

func (e *Engine) reserveReleased(problem recordlog.Problem) {
	r := &e.recovery
	r.initLocked()
	r.runs[RunID(problem.ID)] = true
	if problem.RequestID != "" {
		r.requests[problem.RequestID] = true
	}
	if problem.SessionID != "" {
		r.sessions[SessionID(problem.SessionID)] = RunID(problem.ID)
	}
}

func (e *Engine) noteProblem(problem recordlog.Problem) {
	r := &e.recovery
	r.problems = append(r.problems, problem)
	r.initLocked()
	if problem.Kind == "run" {
		r.runs[RunID(problem.ID)] = true
		if problem.Attributed && problem.RequestID != "" {
			r.requests[problem.RequestID] = true
		}
		if problem.Attributed && problem.SessionID != "" {
			r.sessions[SessionID(problem.SessionID)] = RunID(problem.ID)
		}
	}
	if problem.Attributed {
		r.workspaces[problem.Workspace] = true
	} else {
		r.opaque = true
	}
}

func (e *Engine) checkWorkspaceAvailableLocked(workspace string) error {
	return e.recovery.workspaceAvailable(workspace)
}

func (state *recoveryState) workspaceAvailable(workspace string) error {
	if state.opaque {
		return fmt.Errorf("%w: unattributed journal prevents new execution", ErrQuarantined)
	}
	for held := range state.workspaces {
		if overlapWorkspace(held, workspace) {
			return fmt.Errorf("%w: workspace execution is held", ErrQuarantined)
		}
	}
	return nil
}

func (e *Engine) quarantinedRunLocked(id RunID) bool {
	return id != "" && e.recovery.runs[id]
}

func (e *Engine) quarantinedRequestLocked(id string) bool {
	return id != "" && e.recovery.requests[id]
}

func (e *Engine) Recovery() []recordlog.Problem {
	e.mu.Lock()
	defer e.mu.Unlock()
	problems := append([]recordlog.Problem{}, e.recovery.problems...)
	sort.Slice(problems, func(i, j int) bool {
		a, b := problems[i], problems[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Sequence != b.Sequence {
			return a.Sequence < b.Sequence
		}
		return a.Code < b.Code
	})
	return problems
}
