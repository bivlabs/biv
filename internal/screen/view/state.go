package view

import (
	"errors"
	"slices"

	p "github.com/bivlabs/biv/core/protocol"
)

type State struct {
	Language      string
	TurnThreads   map[p.TurnID]p.ThreadID
	Threads       map[p.ThreadID]p.Thread
	ActiveTurns   map[p.TurnID]p.Turn
	FailedTurns   map[p.ThreadID]p.Turn
	Items         map[p.ItemID]p.Item
	Order         []p.ItemID
	Approvals     map[string]p.Approval
	Questions     map[string]p.Question
	Auth          []p.AuthState
	AuthUpdate    *p.AuthChanged
	Computer      *p.Computer
	Quota         []p.QuotaWindow
	QuotaUpdate   *p.Change
	Provider      string
	Slots         []p.ModelSlot
	Answered      map[p.ThreadID]string
	Seq           uint64
	Incarnation   string
	PicturesLocal *bool
	Removed       []p.ThreadRemoved

	Resolution *GateResolution

	LastTerminal struct {
		ID    p.TurnID
		State p.TurnState
	}
}

func empty() State {
	return State{TurnThreads: map[p.TurnID]p.ThreadID{}, Threads: map[p.ThreadID]p.Thread{}, ActiveTurns: map[p.TurnID]p.Turn{}, Items: map[p.ItemID]p.Item{}, Approvals: map[string]p.Approval{}, Questions: map[string]p.Question{}}
}

func (s *State) Reset(a p.AttachResult) error {
	v := a.Snapshot
	if a.Mode != p.AttachSnapshot || v == nil || a.Incarnation == "" {
		return errors.New("expected snapshot with incarnation")
	}
	next := empty()
	next.Seq, next.Incarnation, next.PicturesLocal, next.Answered = a.Seq, a.Incarnation, s.PicturesLocal, s.Answered
	next.Quota, next.Auth, next.Computer, next.Provider, next.Slots = v.Quota, slices.Clone(v.Auth), v.Computer, v.Provider, v.Slots
	next.QuotaUpdate = &p.Change{}
	for _, t := range v.Threads {
		next.Threads[t.ID] = t
	}
	for _, n := range v.Removed {
		n.Seq = a.Seq
		next.Removed = append(next.Removed, n)
	}
	for _, t := range v.Running {
		next.turn(t, true)
	}
	for _, a := range v.Approvals {
		next.Approvals[a.ID] = a
	}
	for _, q := range v.Questions {
		next.Questions[q.ID] = q
	}
	*s = next
	return nil
}

func (s *State) put(i p.Item) {
	if _, ok := s.Items[i.ID]; !ok {
		s.Order = append(s.Order, i.ID)
	}
	s.Items[i.ID] = i
}

func (s *State) turn(t p.Turn, active bool) {
	if s.TurnThreads == nil {
		s.TurnThreads = make(map[p.TurnID]p.ThreadID)
	}
	s.TurnThreads[t.ID] = t.Thread
	for _, i := range t.Items {
		s.put(i)
	}
	t.Items = nil
	delete(s.FailedTurns, t.Thread)
	if !active && t.State == p.TurnFailed {
		if s.FailedTurns == nil {
			s.FailedTurns = make(map[p.ThreadID]p.Turn)
		}
		s.FailedTurns[t.Thread] = t
	}
	if active {
		s.ActiveTurns[t.ID] = t
	} else {
		s.LastTerminal.ID, s.LastTerminal.State = t.ID, t.State
		delete(s.ActiveTurns, t.ID)
		if t.Provider != "" {
			if s.Answered == nil {
				s.Answered = make(map[p.ThreadID]string)
			}
			s.Answered[t.Thread] = t.Provider
		}
	}
}
