package screen

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type scrollbackFlushed struct{}

func (m *Model) commitFinished() tea.Cmd {
	if m.frame.Full || m.frame.Size == parts.Tiny || len(m.state.Order) == 0 {
		return m.flush()
	}
	if !m.headerPrinted {
		m.printQueue = append(m.printQueue, m.header()...)
		m.printQueue = append(m.printQueue, startRows(m, m.frame.Width)...)
		m.startNotes = nil
		lastTimeClear(m)
		reminderNoteClear(m)
		movedNoteClear(m)
		if len(m.away) != 0 {
			m.printQueue = append(m.printQueue, awayLine(m))
			m.away = nil
		}
		m.headerPrinted = true
	}
	if m.render != nil {
		steps := runs(m)
		steps.handoutInPlace = nil
		var last p.ItemID
		defer func() {
			if last != "" {
				remember(m, last)
			}
		}()
		for at, id := range m.state.Order {
			m.printQueue = append(m.printQueue, skillsAskPrint(m, at)...)
			if m.printed[id] {
				continue
			}
			if m.gates.settling[id] != nil || steps.pending(m, id) {
				return m.flush()
			}
			i := m.state.Items[id]
			switch i.State {
			case p.ItemCompleted, p.ItemFailed, p.ItemResultUnknown:
				if text := steps.line(m, id); text != "" {
					m.printQueue = append(m.printQueue, text)
					m.printedRow[id] = true
					last = id
				}
				m.printed[id] = true
			default:
				return m.flush()
			}
		}
		m.printQueue = append(m.printQueue, skillsAskPrint(m, len(m.state.Order))...)
	}
	return m.flush()
}

func (m *Model) flush() tea.Cmd {
	if m.printing || len(m.printQueue) == 0 {
		return nil
	}
	cmd := tea.Println(strings.Join(m.printQueue, "\n"))
	m.printQueue = nil
	m.printing = true
	return tea.Sequence(cmd, func() tea.Msg { return scrollbackFlushed{} })
}
