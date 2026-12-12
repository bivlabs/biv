package parts

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	skillsAnswerMaxTwoCol = 20
	skillsAnswerMaxOneCol = 10
)

func SkillsAnswer(f Frame, titles []string) []string {
	cleaned := skillsAnswerClean(titles)
	if f.Size == Tiny {
		return skillsAnswerTiny(f, cleaned)
	}
	c, t := f.Copy.SkillsAnswer, f.Theme
	boxW := f.Block
	if boxW > 88 {
		boxW = 88
	}
	if boxW < 16 {
		boxW = max(16, f.Width-4)
	}
	inner := max(8, boxW-4)

	if len(cleaned) == 0 {
		body := skillsAnswerWrap(c.Empty, inner, t.Dim.Inherit(t.Band))
		return Box(boxW, c.Title, t.Info, t.Band, body)
	}

	var body []string
	body = append(body, skillsAnswerWrap(c.Lead, inner, t.Ink.Inherit(t.Band))...)
	body = append(body, "")

	twoCol := len(cleaned) >= 5 && inner >= 52
	limit := skillsAnswerMaxOneCol
	if twoCol {
		limit = skillsAnswerMaxTwoCol
	}
	shown := cleaned
	overflow := 0
	if len(cleaned) > limit {
		shown = cleaned[:limit]
		overflow = len(cleaned) - limit
	}

	if twoCol {
		body = append(body, skillsAnswerTwoCol(shown, inner, t.Faint.Inherit(t.Band), t.Ink.Inherit(t.Band), t.Band)...)
	} else {
		body = append(body, skillsAnswerOneCol(shown, inner, t.Faint.Inherit(t.Band), t.Ink.Inherit(t.Band))...)
	}
	if overflow > 0 {
		body = append(body, t.Faint.Inherit(t.Band).Render(fmt.Sprintf(c.More, overflow)))
	}

	body = append(body, "")
	body = append(body, skillsAnswerWrap(c.Everyday, inner, t.Dim.Inherit(t.Band))...)
	body = append(body, skillsAnswerWrap(c.Hint, inner, t.Faint.Inherit(t.Band))...)
	return Box(boxW, c.Title, t.Info, t.Band, body)
}

func skillsAnswerClean(titles []string) []string {
	out := make([]string, 0, len(titles))
	for _, raw := range titles {
		s := strings.Join(strings.Fields(oneLine(raw)), " ")
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func skillsAnswerWrap(text string, width int, style lipgloss.Style) []string {
	lines := helpWrapLines(text, width)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, style.Render(line))
	}
	return out
}

func skillsAnswerOneCol(titles []string, inner int, bulletStyle, inkStyle lipgloss.Style) []string {
	titleW := max(4, inner-2)
	out := make([]string, 0, len(titles))
	for _, title := range titles {
		out = append(out, bulletStyle.Render("· ")+inkStyle.Render(FitText(title, titleW)))
	}
	return out
}

func skillsAnswerTwoCol(titles []string, inner int, bulletStyle, inkStyle, surface lipgloss.Style) []string {
	colW := (inner - 2) / 2
	titleW := max(4, colW-2)
	rows := (len(titles) + 1) / 2
	out := make([]string, 0, rows)
	for r := range rows {
		leftText := FitText(titles[r], titleW)
		left := bulletStyle.Render("· ") + inkStyle.Render(leftText)
		rightIdx := r + rows
		if rightIdx >= len(titles) {
			out = append(out, left)
			continue
		}
		pad := max(0, colW-2-ansi.StringWidth(leftText)) + 2
		rightText := FitText(titles[rightIdx], titleW)
		right := bulletStyle.Render("· ") + inkStyle.Render(rightText)
		out = append(out, left+surface.Render(strings.Repeat(" ", pad))+right)
	}
	return out
}

func skillsAnswerTiny(f Frame, titles []string) []string {
	c, t := f.Copy.SkillsAnswer, f.Theme
	inner := max(1, f.Width-2)
	if len(titles) == 0 {
		return []string{t.Info.Render("· ") + t.Dim.Render(FitText(c.Empty, inner))}
	}
	list := strings.Join(titles, ", ")
	if len(titles) > skillsAnswerMaxTwoCol {
		list = strings.Join(titles[:skillsAnswerMaxTwoCol], ", ") + " " + fmt.Sprintf(c.More, len(titles)-skillsAnswerMaxTwoCol)
	}
	return []string{
		t.Info.Render("· ") + t.Ink.Render(FitText(c.Lead, inner)),
		"  " + t.Dim.Render(FitText(list, inner)),
		"  " + t.Faint.Render(FitText(c.Hint, inner)),
	}
}
