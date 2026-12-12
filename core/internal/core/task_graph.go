package core

import (
	"fmt"
)

func (e *Engine) descendantLocked(id, ancestor RunID) bool {
	for range 4 {
		active, ok := e.runs[id]
		if !ok {
			return false
		}
		run, _ := active.journal.state()
		if run.ParentRunID == "" {
			return false
		}
		if run.ParentRunID == ancestor {
			return true
		}
		id = run.ParentRunID
	}
	return false
}

func (e *Engine) hasRunningDescendantLocked(id RunID) bool {
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.State == Running && e.descendantLocked(run.ID, id) {
			return true
		}
	}
	return false
}

func (e *Engine) cancelChildrenLocked(id RunID) {
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if !e.descendantLocked(run.ID, id) {
			continue
		}
		if active.cancel != nil {
			active.cancel()
		}
		e.Processes.CancelRun(string(run.ID))
	}
}

func (e *Engine) cancelChildren(id RunID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancelChildrenLocked(id)
}

func (e *Engine) relatedLocked(from, to Run) bool {
	return from.ID == to.ID || taskRoot(from) == taskRoot(to) &&
		(from.TeamID != "" && from.TeamID == to.TeamID ||
			e.descendantLocked(from.ID, to.ID) || e.descendantLocked(to.ID, from.ID))
}

func (e *Engine) claimEffect(run Run) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkEffectLocked(run); err != nil {
		return nil, err
	}
	e.effects[run.ID] = true
	return func() {
		e.mu.Lock()
		delete(e.effects, run.ID)
		close(e.effectChanged)
		e.effectChanged = make(chan struct{})
		e.mu.Unlock()
	}, nil
}

func (e *Engine) checkEffectLocked(run Run) error {
	if err := admitTurnEffect(e.config, e.runs[run.ID], run); err != nil {
		return err
	}
	if err := goalEffectLocked(e.goals, e.closed, e.checkWorkspaceAvailableLocked, run); err != nil {
		return err
	}
	if e.graphWaitingLocked(run.ID) {
		return fmt.Errorf("%w: graph node has not started", ErrConflict)
	}
	if e.graphProcessActiveLocked(taskRoot(run), run.ID) {
		return fmt.Errorf("%w: a graph workspace process is still active", ErrConflict)
	}
	for id := range e.effects {
		other, _ := e.runs[id].journal.state()
		if taskRoot(other) == taskRoot(run) && !writersDisjoint(run, other) {
			return fmt.Errorf("%w: another task is modifying the shared workspace", ErrConflict)
		}
	}
	for _, active := range e.runs {
		other, _ := active.journal.state()
		if other.State == Running && (other.Request.AllowWrite || other.Request.AllowExec) && !copiedRun(other) &&
			!e.graphWaitingLocked(other.ID) && e.descendantLocked(other.ID, run.ID) {
			return fmt.Errorf("%w: wait for the delegated writer before modifying the workspace", ErrConflict)
		}
	}
	return nil
}
