package parts

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type HelpState struct {
	Commands    []Command
	ShowMention bool
}

func HelpRows(f Frame, s HelpState) []string {
	if f.Size == Tiny || f.Width < 20 {
		return nil
	}
	c, t := f.Copy.HelpView, f.Theme
	contentW := min(f.Width-4, 114)
	rowW := max(1, contentW-2)
	rule := "  " + t.Faint.Render(strings.Repeat("─", contentW))

	var rows []string

	rows = append(rows, "  "+t.Ink.Bold(true).Render(fit(c.TryHeading, contentW)))
	for _, ex := range c.Examples {
		quote := "“" + oneLine(ex) + "”"
		wrapped := helpWrapLines(quote, max(1, rowW-2))
		for i, line := range wrapped {
			if i == 0 {
				rows = append(rows, "    "+t.Accent.Render("· ")+t.Ink.Render(line))
			} else {
				rows = append(rows, "      "+t.Ink.Render(line))
			}
		}
	}

	groups := helpKeyGroups(f, s.ShowMention)
	keyW := helpMaxKeyWidth(groups, max(8, rowW/3))
	twoCol := rowW >= 100
	colGap := 4
	colW := (rowW - colGap) / 2

	rows = append(rows, "", rule, "  "+t.Ink.Bold(true).Render(fit(c.KeysHeading, contentW)))
	for _, g := range groups {
		rows = append(rows, "", "  "+t.Accent.Render(fit(g.Title, contentW)))
		if twoCol {
			rows = append(rows, renderHelpKeyPairs(f, g.Rows, keyW, colW, colGap, rowW)...)
		} else {
			for _, item := range g.Rows {
				rows = append(rows, renderHelpKeySingle(f, item, keyW, rowW)...)
			}
		}
	}

	if len(c.SayItems) > 0 {
		rows = append(rows, "", rule, "  "+t.Ink.Bold(true).Render(fit(c.SayHeading, contentW)))
		rows = append(rows, renderHelpSayItems(f, c.SayItems, rowW)...)
	}

	if len(s.Commands) > 0 {
		rows = append(rows, "", rule, "  "+t.Ink.Bold(true).Render(fit(c.CommandsHeading, contentW)))
		rows = append(rows, renderHelpCommands(f, s.Commands, rowW)...)
	}

	return rows
}

func helpKeyGroups(f Frame, showMention bool) []HelpKeyGroup {
	c := f.Copy.HelpView
	groups := make([]HelpKeyGroup, len(c.KeyGroups))
	for i, g := range c.KeyGroups {
		items := make([]HelpKeyRow, 0, len(g.Rows)+1)
		for _, item := range g.Rows {
			if item.EscHint {
				item.Desc = strings.TrimPrefix(f.EscHint("Esc "+item.Desc), "Esc ")
			}
			items = append(items, item)
		}
		if i == 0 && showMention && c.MentionKey.Key != "" {
			items = append(items, c.MentionKey)
		}
		groups[i] = HelpKeyGroup{Title: g.Title, Rows: items}
	}
	return groups
}

func helpMaxKeyWidth(groups []HelpKeyGroup, capW int) int {
	w := 8
	for _, g := range groups {
		for _, item := range g.Rows {
			w = max(w, ansi.StringWidth(oneLine(item.Key)))
		}
	}
	return min(w, capW)
}

func renderHelpKeySingle(f Frame, item HelpKeyRow, keyW, rowW int) []string {
	t := f.Theme
	key := fit(oneLine(item.Key), keyW)
	keyCell := t.Ink.Bold(true).Render(key) + strings.Repeat(" ", max(0, keyW-ansi.StringWidth(key)))
	descW := max(1, rowW-keyW-2)
	lines := helpWrapDesc(item.Desc, descW)
	if len(lines) == 0 {
		return []string{"    " + t.Ink.Bold(true).Render(key)}
	}
	indent := "    " + strings.Repeat(" ", keyW+2)
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if i == 0 {
			out = append(out, "    "+keyCell+"  "+t.Dim.Render(line))
		} else {
			out = append(out, indent+t.Dim.Render(line))
		}
	}
	return out
}

func renderHelpKeyPairs(f Frame, items []HelpKeyRow, keyW, colW, colGap, rowW int) []string {
	var out []string
	gapStr := strings.Repeat(" ", colGap)
	for i := 0; i < len(items); i += 2 {
		if i+1 >= len(items) {
			out = append(out, renderHelpKeySingle(f, items[i], keyW, rowW)...)
			continue
		}
		leftLines := renderHelpColLines(f, items[i], keyW, colW)
		rightLines := renderHelpColLines(f, items[i+1], keyW, colW)
		n := max(len(leftLines), len(rightLines))
		for j := 0; j < n; j++ {
			var leftStyled string
			leftW := 0
			if j < len(leftLines) {
				leftStyled, leftW = leftLines[j].styled, leftLines[j].width
			}
			if j < len(rightLines) {
				pad := strings.Repeat(" ", max(0, colW-leftW))
				out = append(out, "    "+leftStyled+pad+gapStr+rightLines[j].styled)
			} else {
				out = append(out, "    "+leftStyled)
			}
		}
	}
	return out
}

type helpRenderedLine struct {
	styled string
	width  int
}

func renderHelpColLines(f Frame, item HelpKeyRow, keyW, colW int) []helpRenderedLine {
	t := f.Theme
	key := fit(oneLine(item.Key), keyW)
	kw := ansi.StringWidth(key)
	keyPad := strings.Repeat(" ", max(0, keyW-kw))
	descW := max(1, colW-keyW-2)
	lines := helpWrapDesc(item.Desc, descW)
	if len(lines) == 0 {
		return []helpRenderedLine{{styled: t.Ink.Bold(true).Render(key), width: kw}}
	}
	indent := strings.Repeat(" ", keyW+2)
	out := make([]helpRenderedLine, 0, len(lines))
	for i, line := range lines {
		lw := ansi.StringWidth(line)
		if i == 0 {
			out = append(out, helpRenderedLine{
				styled: t.Ink.Bold(true).Render(key) + keyPad + "  " + t.Dim.Render(line),
				width:  keyW + 2 + lw,
			})
		} else {
			out = append(out, helpRenderedLine{
				styled: indent + t.Dim.Render(line),
				width:  keyW + 2 + lw,
			})
		}
	}
	return out
}

func renderHelpSayItems(f Frame, items []HelpSayRow, rowW int) []string {
	t := f.Theme
	quoted := make([]string, len(items))
	maxPhraseW, maxDescW := 0, 0
	for i, item := range items {
		quoted[i] = "“" + oneLine(item.Phrase) + "”"
		maxPhraseW = max(maxPhraseW, ansi.StringWidth(quoted[i]))
		maxDescW = max(maxDescW, ansi.StringWidth(oneLine(item.Desc)))
	}
	if maxPhraseW+2+maxDescW <= rowW {
		out := make([]string, 0, len(items))
		for i, item := range items {
			pad := strings.Repeat(" ", max(0, maxPhraseW-ansi.StringWidth(quoted[i]))+2)
			out = append(out, "    "+t.Ink.Render(quoted[i])+pad+t.Dim.Render(oneLine(item.Desc)))
		}
		return out
	}
	var out []string
	for i, item := range items {
		for _, line := range helpWrapLines(quoted[i], rowW) {
			out = append(out, "    "+t.Ink.Render(line))
		}
		for _, line := range helpWrapLines(item.Desc, max(1, rowW-2)) {
			out = append(out, "      "+t.Dim.Render(line))
		}
	}
	return out
}

func renderHelpCommands(f Frame, cmds []Command, rowW int) []string {
	t := f.Theme
	cmdW := 10
	for _, cmd := range cmds {
		cmdW = max(cmdW, ansi.StringWidth(oneLine(cmd.Name)))
	}
	cmdW = min(cmdW, max(8, rowW/3))
	descW := max(1, rowW-cmdW-2)
	indent := "    " + strings.Repeat(" ", cmdW+2)

	var out []string
	for _, cmd := range cmds {
		name := fit(oneLine(cmd.Name), cmdW)
		desc := oneLine(cmd.Description)
		if desc == "" {
			out = append(out, "    "+t.Accent.Render(name))
			continue
		}
		nameCell := t.Accent.Render(name) + strings.Repeat(" ", max(0, cmdW-ansi.StringWidth(name)))
		lines := helpWrapLines(desc, descW)
		for i, line := range lines {
			if i == 0 {
				out = append(out, "    "+nameCell+"  "+t.Dim.Render(line))
			} else {
				out = append(out, indent+t.Dim.Render(line))
			}
		}
	}
	return out
}

func helpWrapDesc(text string, width int) []string {
	s := oneLine(text)
	if s == "" {
		return nil
	}
	if ansi.StringWidth(s) <= width || !strings.Contains(s, " · ") {
		return helpWrapLines(s, width)
	}
	var out []string
	for _, part := range strings.Split(s, " · ") {
		out = append(out, helpWrapLines(part, width)...)
	}
	return out
}

func helpWrapLines(text string, width int) []string {
	s := oneLine(text)
	if s == "" {
		return nil
	}
	raw := strings.Split(ansi.Wrap(s, max(1, width), ""), "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
