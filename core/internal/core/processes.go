package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/processes"
)

func (e *Engine) StartProcess(ctx context.Context, id RunID, request processes.Start) (processes.Record, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return processes.Record{}, ErrClosed
	}
	active, ok := e.runs[id]
	if !ok {
		if e.quarantinedRunLocked(id) {
			return processes.Record{}, ErrQuarantined
		}
		return processes.Record{}, ErrNotFound
	}
	run, _ := active.journal.state()
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return processes.Record{}, err
	}
	if run.State != Running || !run.Request.AllowExec {
		return processes.Record{}, fmt.Errorf("%w: process start requires an active run with exec permission", ErrConflict)
	}
	if err := e.checkEffectLocked(run); err != nil {
		return processes.Record{}, err
	}
	e.mu.Unlock()
	record, err := e.Processes.StartGuarded(ctx, processes.Owner{
		RunID: string(run.ID), SessionID: string(run.SessionID), Workspace: run.Request.Workspace,
		ExecutionPath: run.ExecutionPath}, request,
		func() (func(), error) {
			e.mu.Lock()
			current, _ := active.journal.state()
			var err error
			if e.closed {
				err = ErrClosed
			} else if current.State != Running || !current.Request.AllowExec {
				err = fmt.Errorf("%w: process start requires an active run with exec permission", ErrConflict)
			} else {
				err = e.checkEffectLocked(current)
			}
			if err != nil {
				e.mu.Unlock()
				return nil, err
			}
			return e.mu.Unlock, nil
		})
	e.mu.Lock()
	if err != nil {
		return processes.Record{}, err
	}
	if e.closed {
		return record, ErrClosed
	}
	if err := active.journal.append(Event{Kind: "process_started", Process: &record}); err != nil {
		return processes.Record{}, errors.Join(err, e.Processes.Cancel(record.ID))
	}
	return record, nil
}
