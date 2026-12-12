package screen

import (
	"fmt"
	"strings"

	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func completions(m *Model, limit int) []string {
	if limit < 1 {
		return nil
	}
	matches := m.commandList(m.input.text)
	if len(matches) == 0 {
		return nil
	}
	selected := min(m.commands.selected, len(matches)-1)
	more := len(matches) > limit && limit > 1
	if more {
		limit--
	}
	first := max(0, selected-limit+1)
	var lines []string
	for i := first; i < min(first+limit, len(matches)); i++ {
		c := matches[i]
		mark, style := "  ", m.frame.Theme.Dim
		if i == selected {
			mark, style = "› ", m.frame.Theme.Accent.Bold(true)
		}
		lines = append(lines, style.Render(fmt.Sprintf("  %s%-10s %s", mark, c.Name, c.Description)))
	}
	if more {
		lines = append(lines, m.frame.Theme.Faint.Render(fmt.Sprintf(m.words("    … %d more · ↑↓ Move · /help for all", "    … %d개 더 · ↑↓ 이동 · /help 전체 보기"), len(matches)-limit)))
	}
	return lines
}

func helpRows(m *Model) []string {
	return parts.HelpRows(m.frame, parts.HelpState{Commands: m.commandList("/"), ShowMention: true})
}

func helpKey(m *Model, k string) {
	switch k {
	case "esc", "?":
		m.help, m.commands.helpTop = false, 0
	case "up", "pgup", "down", "pgdown":
		n := 1
		if strings.HasPrefix(k, "pg") {
			n = m.frame.DetailRoom()
		}
		if k == "up" || k == "pgup" {
			n = -n
		}
		m.commands.helpTop = max(0, min(m.commands.helpTop+n, len(helpRows(m))-m.frame.DetailRoom()))
	}
}

func helpFrame(m *Model) string {
	f := m.frame
	rows := helpRows(m)
	n := f.DetailRoom()
	top := max(0, min(m.commands.helpTop, len(rows)-n))
	keys := f.EscHint(f.Copy.Usage.Close)
	if len(rows) > n {
		keys = f.Copy.Detail.Scroll + " · " + keys
	}
	header := append(f.Header(f.Copy.Help, "", false), "")
	bottom := []string{f.Theme.Faint.Render(strings.Repeat("─", f.Width)), strings.Repeat(" ", max(0, f.Width-ansi.StringWidth(keys))) + f.Theme.Dim.Render(keys)}
	for i := range rows {
		rows[i] = ansi.Truncate(rows[i], f.Width, "…")
	}
	return f.Join(header, rows[top:min(top+n, len(rows))], nil, withExitNotice(m, bottom), true)
}
