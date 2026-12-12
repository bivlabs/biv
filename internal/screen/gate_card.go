package screen

import (
	"fmt"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/displaywidth"
)

func privateValueState(g *gate) parts.PrivateValueState {
	var before, all int
	graphemes := displaywidth.StringGraphemes(g.text.text)
	for end := 0; graphemes.Next(); all++ {
		if end += len(graphemes.Value()); end <= g.text.pos {
			before++
		}
	}
	return parts.PrivateValueState{Host: g.q.Private.Where, Purpose: g.q.Display.Doing, Length: all, CaretFromEnd: all - before}
}

func privateValueCard(m *Model, g *gate) []string {
	s := privateValueState(g)
	g.cursorX, g.cursorY = parts.PrivateValueFieldCursor(m.frame, s)
	return parts.PrivateValueCard(m.frame, s)
}

func briefCheckCard(q *p.Question) bool {
	return q != nil && q.Required && q.Interview == 0 && !q.Multiple && len(q.Choices) == 1 && q.Choices[0].ID == p.BriefConfirmChoice
}

func gateText(s string) string {
	return strings.Join(strings.Fields(inputText(ansi.Strip(s))), " ")
}

func answerWidth(f parts.Frame) int { return f.Block - 4 - 2 }

func (m *Model) card(height int) []string {
	if rows, open := featureCard(m, height); open {
		return rows
	}
	g := m.gates.front()
	if g == nil {
		return nil
	}
	f := m.frame
	raw := g.display()
	if g.a != nil && raw.Summary == "" && ansi.StringWidth(gateText(raw.Doing)) > min(60, f.Block-4) {
		raw.Summary, raw.Doing = raw.Doing, ""
	}
	d := parts.BoundDisplay(raw, f.Block-4)
	if !g.shown {
		g.shown, g.shownAt = true, m.now()
	}
	if g.q != nil && g.q.Private != nil {
		return privateValueCard(m, g)
	}
	allow, deny := m.words("Allow once", "이번만 허용"), m.words("Cancel", "취소")
	confirm := m.words("Press Enter again to allow", "한 번 더 Enter로 허용")
	write := m.words("Write your own...", "직접 적기...")
	words := parts.QuestionWords(m.options.Language)
	if f.Size == parts.Tiny {
		rows := f.Gate(d.Title, g.a != nil)
		stop := f.EscHint("")
		withStop := func(line string) string {
			if stop == "" {
				return ansi.Truncate(line, f.Width, "…")
			}
			if room := f.Width - ansi.StringWidth(" · "+stop); room > 0 {
				return ansi.Truncate(line, room, "…") + " · " + stop
			}
			return ansi.Truncate(stop, f.Width, "…")
		}
		if stop != "" && ansi.StringWidth(f.GateKeys(g.a != nil)) > f.Width {
			rows[1] = ansi.Truncate(stop, f.Width, "…")
		}
		if g.q != nil && g.q.Required {
			rows[1] = withStop(words.Select)
		}
		switch {
		case g.armed:
			rows[1] = withStop(confirm)
		case g.a != nil && g.selected != 0:
			rows[1] = withStop("▸ " + deny + " · Enter")
		case g.q != nil && len(g.q.Choices) > 0 && !g.free():
			label, keys := "▸ "+gateText(g.q.Choices[g.selected].Label), " · ↑↓ Enter"
			if g.q.Multiple {
				mark := "[ ] "
				if g.checked[g.selected] {
					mark = "[x] "
				}
				label, keys = mark+label, " · ↑↓ Space Enter"
			}
			if !g.q.Required && stop == "" {
				keys += " Esc"
			}
			room := f.Width - ansi.StringWidth(keys)
			if stop != "" {
				room -= ansi.StringWidth(" · " + stop)
			}
			rows[1] = withStop(ansi.Truncate(label, max(1, room), "…") + keys)
		case g.free() && (g.q.AllowText || g.text.text != ""):
			rows[1] = withStop("› " + gateText(g.text.text) + " · Enter")
		}
		if g.needsAnswer {
			rows[1] = withStop(words.Required)
		}
		return rows
	}
	body := []string{}
	width := f.Block - 4
	if g.q != nil {
		var lines []string
		for line := range strings.SplitSeq(raw.Doing, "\n") {
			lines = append(lines, ansi.Wrap(gateText(line), width, ""))
		}
		d.Doing = strings.Join(lines, "\n")
	}
	briefCheck := briefCheckCard(g.q)
	if rows, ok := parts.ParseBriefLines(raw.Doing); briefCheck && ok {
		body, d.Doing = parts.BriefCheckRows(f, rows, width), ""
	}
	for _, paragraph := range []string{d.Doing, d.Summary} {
		if paragraph != "" {
			body = append(body, strings.Split(paragraph, "\n")...)
		}
	}
	if g.q != nil && raw.Next != "" {
		instruction := handoffInstruction(m, m.state.Items[g.item])
		if instruction == "" {
			instruction = gateText(raw.Next)
		}
		body = append(body, strings.Split(ansi.Wrap(instruction, width, ""), "\n")...)
	}
	if briefCheck {
		body = append(body, "")
	}
	focus := len(body)
	descriptionRows := 0
	option := func(n int, label string, multi bool) {
		marker := "○ "
		if multi {
			marker = "[ ] "
			if g.checked[n] {
				marker = "[x] "
			}
		} else if n == g.selected {
			marker = "● "
		}
		name, recommended := gateText(label), false
		if g.q != nil {
			name, recommended = parts.ChoiceLabel(name)
		}
		t := f.Theme
		surface, ink, bullet := t.Band, t.Ink, t.Ink
		lead := "  " + marker
		if n == g.selected {
			focus = len(body)
			surface, ink, bullet = t.Sel, t.Ink.Bold(true), t.Accent.Bold(true)
			lead = "▸ " + marker
		} else if g.q != nil && parts.DelegateLabel(name) {
			ink, bullet = t.Dim, t.Dim
		}
		line := bullet.Inherit(surface).Render(lead) + ink.Inherit(surface).Render(name)
		if recommended {
			line += surface.Render(" ") + t.Pill(words.Recommendation, n == g.selected)
		}
		body = append(body, line+surface.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))))
		if g.q != nil && n == g.selected && n < len(g.q.Choices) {
			if desc := gateText(g.q.Choices[n].Description); desc != "" {
				indent := strings.Repeat(" ", ansi.StringWidth(lead))
				room := width - len(indent)
				lines := strings.Split(ansi.Wrap(desc, room, ""), "\n")
				descriptionRows = len(lines)
				for _, text := range lines {
					body = append(body, t.Dim.Inherit(surface).Render(indent+text+strings.Repeat(" ", room-ansi.StringWidth(text))))
				}
			}
		}
	}
	tone := f.Theme.Accent
	action, moves := words.Select, words.Move
	if g.a != nil {
		tone = f.Theme.Warn
		if g.a.Effect == "irreversible" {
			tone = f.Theme.Bad
		}
		option(0, allow, false)
		option(1, deny, false)
		moves += "  " + f.EscHint(m.words("Esc Cancel", "Esc 취소")) + m.words("  Ctrl+O Details", "  Ctrl+O 자세히")
		if g.armed {
			action, moves = confirm, f.EscHint(m.words("Esc Back", "Esc 돌아가기"))
		}
	} else {
		for n, c := range g.q.Choices {
			option(n, c.Label, g.q.Multiple)
		}
		if g.q.Multiple {
			moves += m.words("  Space Toggle", "  Space 고르기")
		}
		if esc := f.EscHint(words.Esc(g.q.Required, g.q.Interview)); esc != "" {
			moves += "  " + esc
		}
		if g.free() {
			lines, x, y := g.text.layout(answerWidth(f))
			focus, g.cursorX = len(body)+y, 6+x
			if g.text.text == "" {
				lines[0] = f.Theme.Faint.Render(write)
			}
			for i, line := range lines {
				prefix := "  "
				if i == 0 {
					prefix = "› "
				}
				body = append(body, prefix+line)
			}
		} else if g.q.AllowText {
			option(len(g.q.Choices), write, false)
		}
	}
	count := fmt.Sprintf(m.words("Waiting 1 / %d", "대기 1 / %d"), len(m.gates.queue))
	if g.q != nil && g.q.Interview > 0 {
		count = fmt.Sprintf(words.Badge, g.q.Interview)
	}
	if briefCheck && len(m.gates.queue) == 1 {
		count = m.words("Before starting", "시작 전 확인")
	}
	hint := f.Theme.Pill(action, true) + f.Theme.Dim.Inherit(f.Theme.Band).Render("  "+moves)
	scrollTo := focus + min(descriptionRows, max(0, height-5))
	rows, top := f.Card(d.Title, count, hint, body, scrollTo, max(4, height), tone)
	g.cursorY = focus - top + 1
	return rows
}
