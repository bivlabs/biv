package core

import (
	"context"
	"fmt"
	"reflect"
)

func (e *Engine) startQueueLocked(q *followQueue) {
	if q.worker || e.closed || q.problem != "" || !q.unsettled() {
		return
	}
	if e.checkWorkspaceAvailableLocked(q.key.Workspace) != nil {
		return
	}
	q.worker = true
	e.workers.Add(1)
	go e.executeQueue(q)
}

func (e *Engine) executeQueue(q *followQueue) {
	defer e.workers.Done()
	for {
		e.mu.Lock()
		if e.closed || e.ctx.Err() != nil || q.problem != "" || !q.unsettled() {
			q.worker = false
			e.mu.Unlock()
			return
		}
		cases := []reflect.SelectCase{
			{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(e.ctx.Done())},
			{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(q.changed)},
			{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(e.runsChanged)},
		}
		for _, active := range e.runs {
			run, changed := active.journal.state()
			sameSession := run.ParentRunID == "" && run.SessionID == q.key.SessionID && run.Request.Workspace == q.key.Workspace
			if (sameSession && (run.State == Running || run.ID == q.policy.AfterRunID)) ||
				(run.State == Running && taskRoot(run) == q.policy.AfterRunID) {
				cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(changed)})
				if active.ctx != nil && active.ctx.Err() == nil {
					cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(active.ctx.Done())})
				}
			}
		}
		item, changed, err := e.advanceQueueLocked(q)
		if err != nil {
			q.problem = "queue coordination stopped: " + err.Error()
			close(q.changed)
			q.changed = make(chan struct{})
			q.worker = false
			e.mu.Unlock()
			return
		}
		var dispatch context.Context
		if item != nil {
			dispatch, q.stopDispatch = context.WithCancel(e.ctx)
		}
		e.mu.Unlock()
		if item != nil {
			run, admitErr := e.Submit(dispatch, item.Request)
			e.mu.Lock()
			interrupted := dispatch.Err() != nil
			q.stopDispatch()
			q.stopDispatch = nil
			if !e.closed {
				if admitErr == nil {
					_, err = e.recordQueuedRunLocked(q, *item, run.ID)
				} else if interrupted {
					_, err = q.append(QueueEvent{Kind: "progress", Progress: &QueueProgress{ItemID: item.ID, State: "waiting"}})
				} else {
					policy := q.policy
					policy.Paused, policy.Reason = true, "run admission failed"
					_, err = q.append(QueueEvent{Kind: "progress",
						Progress: &QueueProgress{ItemID: item.ID, State: "waiting", Error: admitErr.Error()},
						Policy:   &policy})
				}
				if err != nil {
					q.problem = "queue admission observation failed: " + err.Error()
					close(q.changed)
					q.changed = make(chan struct{})
				}
			}
			e.mu.Unlock()
			continue
		}
		if changed {
			continue
		}
		reflect.Select(cases)
	}
}

func (e *Engine) advanceQueueLocked(q *followQueue) (*QueueItem, bool, error) {
	if err := e.checkWorkspaceAvailableLocked(q.key.Workspace); err != nil {
		return nil, false, err
	}
	var active *QueueItem
	for _, id := range q.order {
		item := q.items[id]
		if item.State != "submitting" && item.State != "admitted" && item.State != "running" {
			continue
		}
		if active != nil {
			return nil, false, fmt.Errorf("%w: multiple active queue entries", ErrInvalid)
		}
		copy := item
		active = &copy
	}
	if active != nil {
		if active.State == "submitting" {
			if e.quarantinedRequestLocked(active.Request.RequestID) {
				return nil, false, ErrQuarantined
			}
			for _, candidate := range e.runs {
				run, _ := candidate.journal.state()
				if run.Request.RequestID == active.Request.RequestID {
					if !sameAdmissionRequest(run.Request, active.Request) {
						return nil, false, fmt.Errorf("%w: queue admission request differs from its run", ErrConflict)
					}
					changed, err := e.recordQueuedRunLocked(q, *active, run.ID)
					return nil, changed, err
				}
			}
			_, err := q.append(QueueEvent{Kind: "progress", Progress: &QueueProgress{ItemID: active.ID, State: "waiting"}})
			return nil, true, err
		}
		changed, err := e.recordQueuedRunLocked(q, *active, active.RunID)
		return nil, changed, err
	}
	head, ok := sessionHeadLocked(e.runs, q.key)
	if !ok {
		return nil, false, ErrNotFound
	}
	if q.policy.Paused {
		changed, err := q.setHold("paused: "+q.policy.Reason, nil)
		return nil, changed, err
	}
	if head.ID != q.policy.AfterRunID {
		policy := q.policy
		policy.Paused, policy.Reason = true, "session advanced outside this queue"
		changed, err := q.setHold(policy.Reason, &policy)
		return nil, changed, err
	}
	source := e.runs[head.ID]
	source.journal.mu.Lock()
	waitReason := source.journal.index.waitReason()
	source.journal.mu.Unlock()
	if head.State == Running || e.hasRunningDescendantLocked(head.ID) {
		reason := "predecessor or its descendants are running"
		if head.State == Running {
			reason = waitReason
		}
		changed, err := q.setHold(reason, nil)
		return nil, changed, err
	}
	if head.State != Completed && q.policy.ResumeFailure != head.ID {
		policy := q.policy
		policy.Paused, policy.Reason = true, "predecessor ended "+string(head.State)
		changed, err := q.setHold(policy.Reason, &policy)
		return nil, changed, err
	}
	for _, id := range q.order {
		item := q.items[id]
		if item.State != "waiting" {
			continue
		}
		if folderStopping(e, item.Request, nil) {
			return nil, false, nil
		}
		empty := ""
		_, err := q.append(QueueEvent{Kind: "progress",
			Progress: &QueueProgress{ItemID: item.ID, State: "submitting"}, Hold: &empty})
		if err != nil {
			return nil, false, err
		}
		return &item, true, nil
	}
	return nil, false, nil
}
