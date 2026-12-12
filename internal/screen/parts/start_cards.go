package parts

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (f Frame) starterDeck(selected, budget int) []string {
	c, t := f.Copy.Start, f.Theme
	cards := c.Cards[f.Folder.Kind]
	wide := f.Size == Wide
	width := f.Width - 4
	if wide {
		width = 38
	}
	var columns [3][]string
	for i, card := range cards {
		active := i+1 == selected
		surface, border := t.Band, t.Border
		if active {
			surface, border = t.Sel, t.Accent
		}
		edge := border.Inherit(surface).Render
		ink := t.Ink.Bold(true).Inherit(surface).Render
		dim := t.Dim.Inherit(surface).Render
		side := "│"
		if active {
			side = "┃"
		}
		row := func(line string) string {
			return edge(side+" ") + line + surface.Render(strings.Repeat(" ", max(0, width-4-ansi.StringWidth(line)))) + edge(" │")
		}
		head := t.Pill(strconv.Itoa(i+1), active) + ink(" "+card.Title)
		if wide {
			columns[i] = []string{edge("╭" + strings.Repeat("─", width-2) + "╮"), row(head), row(dim(card.Line1)), row(dim(card.Line2)), edge("╰" + strings.Repeat("─", width-2) + "╯")}
		} else {
			desc := fit("  · "+card.Short, width-4-ansi.StringWidth(head))
			columns[i] = []string{row(head + dim(desc))}
		}
	}
	if wide {
		hint := c.DeckTitle + c.SubHint
		rows := []string{center(t.Ink.Bold(true).Render(c.DeckTitle)+t.Faint.Render(c.SubHint)+strings.Repeat(" ", max(0, 116-ansi.StringWidth(hint))), f.Width)}
		for i := range columns[0] {
			if budget < 6 && (i == 0 || i == 4) {
				continue
			}
			rows = append(rows, center(columns[0][i]+" "+columns[1][i]+" "+columns[2][i], f.Width))
		}
		if budget < 4 {
			return rows[1:]
		}
		return rows
	}
	left, right := "╭─ "+c.DeckTitle+" ", " 1–3 + Enter ─╮"
	box := t.Border.Inherit(t.Band).Render
	rows := []string{"  " + box(left+strings.Repeat("─", max(0, width-ansi.StringWidth(left+right)))+right)}
	for _, col := range columns {
		rows = append(rows, "  "+col[0])
	}
	rows = append(rows, "  "+box("╰"+strings.Repeat("─", width-2)+"╯"))
	if budget < 5 {
		return rows[1:4]
	}
	return rows
}
