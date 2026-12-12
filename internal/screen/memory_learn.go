package screen

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type MemoryLearner struct {
	Idle    time.Duration
	Extract func(ctx context.Context, workspace string, thread p.ThreadID) error
}

const (
	memoryLearnBound   = 5 * time.Minute
	memoryLearnFresh   = 15 * time.Minute
	memoryLearnRoom    = 20.0
	memoryLearnLeaving = 10 * time.Second
)

type memoryLearnTarget struct {
	thread    p.ThreadID
	workspace string
}

type memoryLearnRun struct {
	started, done chan struct{}
}

type memoryLearnState struct {
	open    memoryLearnTarget
	queue   []memoryLearnTarget
	running *memoryLearnRun
	gen     int
	armed   bool
	base    context.Context
	stop    context.CancelFunc
	quit    bool
}

type (
	memoryLearnTick struct{ gen int }
	memoryLearnDone struct{ run *memoryLearnRun }
)

func init() {
	register(feature{name: "memory-learn", rank: 90, synced: memoryLearnSynced,
		message: memoryLearnMessage, submitted: memoryLearnSubmitted})
}

func memoryLearnSlot(m *Model) *memoryLearnState {
	s := slot[memoryLearnState](m)
	if s.base == nil {
		s.base, s.stop = context.WithCancel(context.Background())
	}
	return s
}

func memoryLearnSwitched(m *Model) tea.Cmd {
	s := memoryLearnSlot(m)
	if s.open.thread == m.options.Thread {
		return nil
	}
	left := s.open
	s.open = memoryLearnTarget{m.options.Thread, m.options.Workspace}
	s.gen, s.armed = s.gen+1, false
	if left.thread != "" && !leaveMarked(m, left.thread) {
		memoryLearnQueue(s, left)
	}
	return tea.Batch(memoryLearnNext(m), memoryLearnArm(m))
}

func memoryLearnSynced(m *Model) tea.Cmd {
	if switched := memoryLearnSwitched(m); switched != nil {
		return switched
	}
	s := memoryLearnSlot(m)
	if m.activeTurn() != nil {
		s.gen, s.armed = s.gen+1, false
	}
	return tea.Batch(memoryLearnNext(m), memoryLearnArm(m))
}

func memoryLearnSubmitted(m *Model, _ submitResult) tea.Cmd {
	s := memoryLearnSlot(m)
	s.gen, s.armed = s.gen+1, false
	return nil
}

func memoryLearnArm(m *Model) tea.Cmd {
	s := memoryLearnSlot(m)
	idle := m.options.Learn.Idle
	if m.options.Learn.Extract == nil || idle <= 0 || s.armed || s.quit || s.open.thread == "" || m.activeTurn() != nil {
		return nil
	}
	s.armed = true
	gen := s.gen
	return tea.Tick(idle, func(time.Time) tea.Msg { return memoryLearnTick{gen} })
}

func memoryLearnMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	s := memoryLearnSlot(m)
	switch v := msg.(type) {
	case memoryLearnTick:
		if v.gen == s.gen && m.activeTurn() == nil && s.open.thread == m.options.Thread && !leaveMarked(m, s.open.thread) {
			memoryLearnQueue(s, s.open)
		}
	case memoryLearnDone:
		if s.running == v.run {
			s.running = nil
		}
	default:
		return false, nil
	}
	return true, memoryLearnNext(m)
}

func memoryLearnQueue(s *memoryLearnState, t memoryLearnTarget) {
	if !strings.HasPrefix(string(t.thread), string(p.Attended)+p.AttendanceSeparator) || slices.Contains(s.queue, t) {
		return
	}
	s.queue = append(s.queue, t)
}

func memoryLearnNext(m *Model) tea.Cmd {
	s := memoryLearnSlot(m)
	learn := m.options.Learn.Extract
	if learn == nil || s.quit || s.running != nil || len(s.queue) == 0 || len(m.live.ActiveTurns) != 0 {
		return nil
	}
	if !memoryLearnPlanRoom(m) {
		s.queue = nil
		return nil
	}
	next := s.queue[0]
	s.queue = s.queue[1:]
	run := &memoryLearnRun{started: make(chan struct{}), done: make(chan struct{})}
	s.running = run
	ctx, cancel := context.WithTimeout(s.base, memoryLearnBound)
	return func() tea.Msg {
		close(run.started)
		defer close(run.done)
		defer cancel()
		_ = learn(ctx, next.workspace, next.thread)
		return memoryLearnDone{run}
	}
}

func memoryLearnPlanRoom(m *Model) bool {
	now, signedIn := m.now(), false
	for _, account := range m.providers() {
		if account.State != p.SignedIn {
			continue
		}
		signedIn = true
		seen, ok := m.plan.seen[account.Provider]
		if !ok || !seen.confirmed || len(seen.windows) == 0 || now.Sub(seen.at) > memoryLearnFresh {
			return false
		}
		for _, w := range seen.windows {
			left := 100 - w.UsedPercent
			if w.RemainingPercent != nil {
				left = *w.RemainingPercent
			}
			if left < memoryLearnRoom {
				return false
			}
		}
	}
	return signedIn
}

func memoryLearnQuit(m *Model) {
	s := memoryLearnSlot(m)
	s.quit = true
	s.stop()
	run := s.running
	if run == nil {
		return
	}
	select {
	case <-run.started:
	default:
		return
	}
	bound := time.NewTimer(memoryLearnLeaving)
	defer bound.Stop()
	select {
	case <-run.done:
	case <-bound.C:
	}
}
