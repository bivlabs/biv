package scheduling

import (
	"slices"
	"time"
)

func (s *Scheduler) dispatchLocked() {
	if s.ctx.Err() != nil {
		s.shutdownLocked()
		return
	}
	now := s.now()
	for route, until := range s.backoff {
		if !until.After(now) {
			delete(s.backoff, route)
		}
	}
	for i := 0; i < len(s.flows); {
		flow := s.flows[i]
		for j := 0; j < len(flow.waiting); {
			slot := flow.waiting[j]
			if err := slot.ctx.Err(); err != nil {
				s.finishLocked(slot, err)
			} else {
				j++
			}
		}
		if len(flow.waiting) > 0 {
			i++
		}
	}
	for len(s.active) < s.limits.Total {
		var selected *modelSlot
		for i, flow := range s.flows {
			for j, slot := range flow.waiting {
				if reason, _ := s.reasonLocked(slot.ModelCall, now); reason == "" {
					selected = slot
					s.removeWaitingLocked(i, j)
					if len(flow.waiting) > 0 {
						s.flows = append(slices.Delete(s.flows, i, i+1), flow)
					}
					break
				}
			}
			if selected != nil {
				break
			}
		}
		if selected == nil {
			break
		}
		s.grantLocked(selected)
	}
	s.armTimerLocked()
}

func (s *Scheduler) removeWaitingLocked(flowIndex, slotIndex int) {
	flow := s.flows[flowIndex]
	flow.waiting = slices.Delete(flow.waiting, slotIndex, slotIndex+1)
	s.waiting--
	if len(flow.waiting) == 0 {
		s.flows = slices.Delete(s.flows, flowIndex, flowIndex+1)
	}
}

func (s *Scheduler) reasonLocked(call ModelCall, now time.Time) (string, *time.Time) {
	if until, ok := s.backoff[call.route()]; ok && until.After(now) {
		return "provider_backoff", &until
	}
	if len(s.active) >= s.limits.Total {
		return "global_limit", nil
	}
	if s.workspaces[call.Workspace] >= s.limits.PerWorkspace {
		return "workspace_limit", nil
	}
	if s.routes[call.route()] >= s.limits.PerAuthRoute {
		return "auth_route_limit", nil
	}
	return "", nil
}

func (s *Scheduler) DeferRoute(call ModelCall, delay time.Duration) {
	if delay <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		s.shutdownLocked()
		return
	}
	route := call.route()
	until := s.now().Add(delay)
	if until.After(s.backoff[route]) {
		s.backoff[route] = until
	}
	s.dispatchLocked()
}

func (s *Scheduler) armTimerLocked() {
	var earliest time.Time
	for _, until := range s.backoff {
		if earliest.IsZero() || until.Before(earliest) {
			earliest = until
		}
	}
	if earliest.Equal(s.timerAt) {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerAt = earliest
	s.timerEpoch++
	if earliest.IsZero() {
		return
	}
	epoch := s.timerEpoch
	s.timer = time.AfterFunc(earliest.Sub(s.now()), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if epoch != s.timerEpoch {
			return
		}
		s.timer, s.timerAt = nil, time.Time{}
		s.dispatchLocked()
	})
}

func (s *Scheduler) Snapshot(workspace string) ModelSchedulerSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := ModelSchedulerSnapshot{
		ObservedAt: s.now(), Limits: s.limits,
		Active: []ScheduledModelCall{}, Waiting: []ScheduledModelCall{},
	}
	for _, slot := range s.active {
		if workspace == "" || workspace == slot.Workspace {
			result.Active = append(result.Active, slot.ScheduledModelCall)
		}
	}
	for _, flow := range s.flows {
		if workspace != "" && workspace != flow.workspace {
			continue
		}
		for _, slot := range flow.waiting {
			item := slot.ScheduledModelCall
			item.Reason, item.RetryAt = s.reasonLocked(item.ModelCall, result.ObservedAt)
			result.Waiting = append(result.Waiting, item)
		}
	}
	byID := func(a, b ScheduledModelCall) int {
		if a.SlotID < b.SlotID {
			return -1
		}
		if a.SlotID > b.SlotID {
			return 1
		}
		return 0
	}
	slices.SortFunc(result.Active, byID)
	slices.SortFunc(result.Waiting, byID)
	return result
}
