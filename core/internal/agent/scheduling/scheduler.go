package scheduling

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/runstate"
)

type modelSlotState uint8

const (
	modelPending modelSlotState = iota
	modelActive
	modelFinished
)

type modelSlot struct {
	ScheduledModelCall
	ctx       context.Context
	ready     chan struct{}
	state     modelSlotState
	err       error
	handedOff bool
	stop      func() bool
}

type modelFlow struct {
	workspace string
	waiting   []*modelSlot
}

type Scheduler struct {
	mu         sync.Mutex
	ctx        context.Context
	now        func() time.Time
	limits     ModelConcurrency
	nextID     uint64
	active     map[uint64]*modelSlot
	workspaces map[string]int
	routes     map[modelRoute]int
	flows      []*modelFlow
	waiting    int
	backoff    map[modelRoute]time.Time
	timer      *time.Timer
	timerAt    time.Time
	timerEpoch uint64
}

func New(ctx context.Context, limits ModelConcurrency, now func() time.Time) (*Scheduler, error) {
	limits, err := limits.normalized()
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, runstate.ErrClosed
	}
	s := &Scheduler{
		ctx: ctx, limits: limits, now: now,
		active: make(map[uint64]*modelSlot), workspaces: make(map[string]int),
		routes: make(map[modelRoute]int), backoff: make(map[modelRoute]time.Time),
	}
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.shutdownLocked()
	})
	return s, nil
}

func (s *Scheduler) Acquire(ctx context.Context, call ModelCall, note func(ModelWait) error) (func(), error) {
	s.mu.Lock()
	s.dispatchLocked()
	if err := s.contextError(ctx); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	now := s.now()
	reason, retryAt := s.reasonLocked(call, now)
	flow := s.flowLocked(call.Workspace)
	if reason != "" && (s.waiting >= 256 || (flow != nil && len(flow.waiting) >= 64)) {
		s.mu.Unlock()
		return nil, ErrModelQueueFull
	}
	s.nextID++
	slot := &modelSlot{
		ScheduledModelCall: ScheduledModelCall{ModelCall: call, SlotID: s.nextID, QueuedAt: now},
		ctx:                ctx, ready: make(chan struct{}),
	}
	queued := reason != ""
	if queued {
		if flow == nil {
			flow = &modelFlow{workspace: call.Workspace}
			s.flows = append(s.flows, flow)
		}
		flow.waiting = append(flow.waiting, slot)
		s.waiting++
	} else {
		s.grantLocked(slot)
	}
	slot.stop = context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !slot.handedOff {
			s.finishLocked(slot, ctx.Err())
			s.dispatchLocked()
		}
	})
	s.mu.Unlock()

	fail := func(err error) (func(), error) {
		s.mu.Lock()
		s.finishLocked(slot, err)
		s.dispatchLocked()
		s.mu.Unlock()
		if queued && note != nil {
			err = errors.Join(err, note(ModelWait{
				State: "cancelled", Purpose: call.Purpose,
				Milliseconds: s.now().Sub(now).Milliseconds(),
			}))
		}
		return nil, err
	}
	if queued {
		if note != nil {
			if err := note(ModelWait{State: "waiting", Reason: reason, Purpose: call.Purpose, RetryAt: retryAt}); err != nil {
				return fail(err)
			}
		}
		select {
		case <-slot.ready:
		case <-ctx.Done():
		case <-s.ctx.Done():
		}
		s.mu.Lock()
		err := s.admissionErrorLocked(slot)
		s.mu.Unlock()
		if err != nil {
			return fail(err)
		}
		if note != nil {
			if err := note(ModelWait{
				State: "admitted", Purpose: call.Purpose,
				Milliseconds: s.now().Sub(now).Milliseconds(),
			}); err != nil {
				return fail(err)
			}
		}
	}
	s.mu.Lock()
	err := s.admissionErrorLocked(slot)
	if err == nil {
		slot.handedOff = true
		slot.stop()
	}
	s.mu.Unlock()
	if err != nil {
		return fail(err)
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.finishLocked(slot, nil)
		s.dispatchLocked()
	}, nil
}

func (s *Scheduler) contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.ctx.Err() != nil {
		return runstate.ErrClosed
	}
	return nil
}

func (s *Scheduler) admissionErrorLocked(slot *modelSlot) error {
	if err := s.contextError(slot.ctx); err != nil {
		return err
	}
	return slot.err
}

func (s *Scheduler) flowLocked(workspace string) *modelFlow {
	for _, flow := range s.flows {
		if flow.workspace == workspace {
			return flow
		}
	}
	return nil
}

func (s *Scheduler) grantLocked(slot *modelSlot) {
	slot.state = modelActive
	s.active[slot.SlotID] = slot
	s.workspaces[slot.Workspace]++
	s.routes[slot.ModelCall.route()]++
	close(slot.ready)
}

func (s *Scheduler) finishLocked(slot *modelSlot, err error) {
	switch slot.state {
	case modelPending:
	findPending:
		for i, flow := range s.flows {
			for j, pending := range flow.waiting {
				if pending == slot {
					s.removeWaitingLocked(i, j)
					break findPending
				}
			}
		}
		close(slot.ready)
	case modelActive:
		delete(s.active, slot.SlotID)
		s.workspaces[slot.Workspace]--
		if s.workspaces[slot.Workspace] == 0 {
			delete(s.workspaces, slot.Workspace)
		}
		route := slot.ModelCall.route()
		s.routes[route]--
		if s.routes[route] == 0 {
			delete(s.routes, route)
		}
	case modelFinished:
		return
	}
	slot.state, slot.err = modelFinished, err
	if slot.stop != nil {
		slot.stop()
	}
}

func (s *Scheduler) shutdownLocked() {
	for len(s.flows) > 0 {
		s.finishLocked(s.flows[0].waiting[0], runstate.ErrClosed)
	}
	for _, slot := range s.active {
		s.finishLocked(slot, runstate.ErrClosed)
	}
	clear(s.backoff)
	s.armTimerLocked()
}
