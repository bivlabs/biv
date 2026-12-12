package screen

import (
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

const notifyLong = 30 * time.Second

const (
	notifyNone = iota
	notifyDone
	notifyStopped
)

type notifySlot struct {
	thread  p.ThreadID
	turn    p.TurnID
	started time.Time
	ended   int
	cards   map[gateID]bool
	seen    bool
	blurred bool
	ring    func() tea.Cmd
}

func init() {
	register(feature{name: "notify", rank: 30, synced: notifySynced, message: notifyMessage})
}

func notifyTitle(m *Model) string {
	switch s := slot[notifySlot](m); {
	case m.gates.front() != nil:
		return m.words("Biv - needs you", "Biv - 확인이 필요해요")
	case m.activeTurn() != nil:
		return m.words("Biv - working", "Biv - 일하는 중")
	case s.ended == notifyDone:
		return m.words("Biv - done", "Biv - 다 됐어요")
	case s.ended == notifyStopped:
		return m.words("Biv - stopped", "Biv - 멈췄어요")
	}
	return "Biv"
}

func notifyView(m *Model, v tea.View) tea.View {
	v.WindowTitle, v.ReportFocus = notifyTitle(m), true
	return v
}

func notifyMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	switch msg.(type) {
	case tea.FocusMsg:
		slot[notifySlot](m).blurred = false
	case tea.BlurMsg:
		slot[notifySlot](m).blurred = true
	}
	return false, nil
}

func notifyPending(m *Model) map[gateID]bool {
	here := func(t p.TurnID) bool {
		turn, ok := m.state.ActiveTurns[t]
		return ok && turn.Thread == m.options.Thread
	}
	cards := map[gateID]bool{}
	for id, a := range m.state.Approvals {
		if here(a.Turn) && a.Decision == nil {
			cards[gateID{id, a.SHA256, a.Revision, false}] = true
		}
	}
	for id, q := range m.state.Questions {
		if here(q.Turn) && q.Answer == nil && !q.Expired {
			cards[gateID{id, q.SHA256, q.Revision, true}] = true
		}
	}
	return cards
}

func notifySynced(m *Model) tea.Cmd {
	s := slot[notifySlot](m)
	if m.options.Thread != s.thread {
		*s = notifySlot{thread: m.options.Thread, blurred: s.blurred, ring: s.ring}
	}
	ring := false
	old := false
	if t := m.activeTurn(); t != nil {
		s.turn, s.started, s.ended = t.ID, t.StartedAt, notifyNone
		old = !t.StartedAt.IsZero() && m.now().Sub(t.StartedAt) > notifyLong
	} else if s.turn != "" {
		last := m.state.LastTerminal
		ours := last.ID == s.turn
		s.ended = notifyStopped
		if ours && last.State == p.TurnCompleted {
			s.ended = notifyDone
		}
		byItself := ours && (last.State == p.TurnCompleted || last.State == p.TurnFailed)
		ring = byItself && !s.started.IsZero() && m.now().Sub(s.started) > notifyLong
		s.turn = ""
	}
	cards := notifyPending(m)
	if s.seen && !ring {
		for id := range cards {
			if !s.cards[id] && (s.blurred || old) {
				ring = true
			}
		}
	}
	s.cards, s.seen = cards, true
	if !ring {
		return nil
	}
	if s.ring != nil {
		return s.ring()
	}
	return tea.Raw("\a")
}
