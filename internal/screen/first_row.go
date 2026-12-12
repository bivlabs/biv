package screen

import (
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func settleFirstRow(m *Model, previous, current p.TurnID) {
	if m.waitingSince == nil {
		return
	}
	if previous != "" && previous != current || m.gates.front() != nil {
		m.waitingSince = nil
		return
	}
	if current != "" {
		for _, id := range m.state.Order {
			i := m.state.Items[id]
			if i.Turn == current && i.Role != p.RoleUser && strings.TrimSpace(ansi.Strip(m.itemLine(i))) != "" {
				m.waitingSince = nil
				return
			}
		}
	}
}

func firstRow(m *Model, now time.Time) string {
	t := m.frame.Theme
	line := "  " + t.Tool.Render(parts.RunningMark(m.spin, t.Motion)) + " " +
		t.Ink.Render(m.words("Looking into your request", "요청을 살펴보고 있어요"))
	if age := now.Sub(*m.waitingSince) - 2*time.Second; age >= 0 && t.Motion {
		pos := int(age/parts.Beat) % 6
		line += " " + t.Faint.Render(strings.Repeat("░", pos)) + t.Tool.Render("█") + t.Faint.Render(strings.Repeat("░", 5-pos))
	}
	return line
}
