package parts

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func Box(width int, title string, border, surface lipgloss.Style, lines []string) []string {
	edge := border.Inherit(surface).Render
	top := "╭"
	if title != "" {
		top += "─ " + fit(title, width-5) + " "
	}
	rows := []string{"  " + edge(top+strings.Repeat("─", max(0, width-1-ansi.StringWidth(top)))+"╮")}
	for _, line := range lines {
		line = ansi.Truncate(line, width-4, "…")
		rows = append(rows, "  "+edge("│ ")+line+surface.Render(strings.Repeat(" ", max(0, width-4-ansi.StringWidth(line))))+edge(" │"))
	}
	return append(rows, "  "+edge("╰"+strings.Repeat("─", width-2)+"╯"))
}
