package parts

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type PlanChoiceState struct {
	Selected     int
	InEffect     string
	Reading      bool
	SignedIn     map[string]bool
	LastAnswered string
	Running      bool
}

func PlanChoiceCard(f Frame, s PlanChoiceState) []string {
	c, t := f.Copy.PlanChoice, f.Theme
	selected := max(0, min(2, s.Selected))
	inEffect := strings.ToLower(strings.TrimSpace(s.InEffect))
	lastPlan := resolvePlanDisplay(s.LastAnswered)

	if f.Size == Tiny {
		return planChoiceTiny(f, s, selected)
	}

	w := max(12, f.Block-4)
	var body []string

	if lastPlan != "" {
		line := t.Info.Inherit(t.Band).Render("· ") + t.Dim.Inherit(t.Band).Render(fmt.Sprintf(c.LastAnswered, lastPlan))
		body = append(body, line)
	}
	if s.Reading {
		line := t.Accent.Inherit(t.Band).Render(RunningMark(f.Spin, t.Motion)+" ") + t.Dim.Inherit(t.Band).Render(c.Reading)
		body = append(body, line)
	}
	if len(body) > 0 {
		body = append(body, "")
	}

	focusRow := 0
	if selected == 0 {
		focusRow = len(body)
	}
	body = append(body, planChoiceRow(f, c.Auto, selected == 0, inEffect == "auto", true, w))
	for _, hintRow := range wrapStyled(c.AutoHint, max(12, w-4), t.Dim.Inherit(t.Band)) {
		body = append(body, "    "+hintRow)
	}

	for _, opt := range []struct {
		index    int
		key      string
		provider string
		label    string
	}{
		{1, "chatgpt", "openai", c.ChatGPT},
		{2, "claude", "anthropic", c.Claude},
	} {
		if selected == opt.index {
			focusRow = len(body)
		}
		signedIn := s.SignedIn[opt.provider]
		body = append(body, planChoiceRow(f, opt.label, selected == opt.index, inEffect == opt.key, signedIn, w))
	}

	if s.Running {
		body = append(body, "")
		body = append(body, bulletLines("· ", t.Info.Inherit(t.Band), t.Dim.Inherit(t.Band), c.Running, w)...)
	}

	hint := t.Dim.Bold(true).Inherit(t.Band).Render(planChoiceKeys(f))
	height := max(7, min(f.Height-4, len(body)+4))
	card, _ := f.Card(c.Title, "/model", hint, body, focusRow, height, t.Accent)
	return card
}

func planChoiceRow(f Frame, label string, selected, inEffect, signedIn bool, w int) string {
	c, t := f.Copy.PlanChoice, f.Theme
	prefix := "  ○ "
	labelStyle := t.Ink.Inherit(t.Band)
	if !signedIn {
		labelStyle = t.Dim.Inherit(t.Band)
	}
	if selected {
		prefix = "▸ ● "
		labelStyle = t.Accent.Bold(true).Inherit(t.Band)
	}
	row := labelStyle.Render(prefix + label)

	var tags []string
	if inEffect {
		tags = append(tags, t.OK.Bold(true).Inherit(t.Band).Render("✓ "+c.InEffect))
	}
	if !signedIn {
		tagStyle := t.Dim.Inherit(t.Band)
		if selected {
			tagStyle = t.Warn.Inherit(t.Band)
		}
		tags = append(tags, tagStyle.Render(c.NotConnected))
	}
	if len(tags) > 0 {
		sep := t.Faint.Inherit(t.Band).Render(" · ")
		row = row + "  " + strings.Join(tags, sep)
	}
	return ansi.Truncate(row, w, "…")
}

func planChoiceKeys(f Frame) string {
	keys := f.Copy.PlanChoice.Keys
	if !f.ControlActive || f.Copy.StopControl == "" {
		return keys
	}
	if i := strings.LastIndex(keys, " · "); i >= 0 {
		return keys[:i+len(" · ")] + f.Copy.StopControl
	}
	return f.Copy.StopControl
}

func planChoiceTiny(f Frame, s PlanChoiceState, selected int) []string {
	c, t := f.Copy.PlanChoice, f.Theme
	row1 := t.Accent.Bold(true).Render(fit(c.Title, f.Width))

	choices := [3]string{c.Auto, c.ChatGPT, c.Claude}
	left := "▸ " + choices[selected]
	leftStyle := t.Ink
	if s.Reading {
		left = RunningMark(f.Spin, t.Motion) + " " + c.Reading
		leftStyle = t.Dim
	}

	esc := f.EscHint(f.Copy.Usage.Close)
	tail := " · " + esc
	room := f.Width - ansi.StringWidth(tail)
	if room < 12 {
		return []string{row1, t.Dim.Render(fit(esc, f.Width))}
	}
	row2 := leftStyle.Render(fit(left, room)) + t.Faint.Render(" · ") + t.Dim.Render(esc)
	return []string{row1, row2}
}
