package parts

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

type UsedState struct {
	Conversation UsedSpan
	ThisWeek     UsedSpan
	LastWeek     UsedSpan
	Elsewhere    bool
}

type UsedSpan struct {
	Turns    int
	Measured int
	Plan     []p.PlanShare
}

func (u UsedSpan) measured() bool { return u.Measured > 0 && len(u.Plan) > 0 }
func (u UsedSpan) partial() bool  { return u.measured() && u.Turns > u.Measured }

type usedPlanEntry struct {
	provider string
	window   string
	pct      float64
	hasValue bool
}

func UsedRows(f Frame, s UsedState) []string {
	c, t := f.Copy.Used, f.Theme
	if f.Size == Tiny {
		return usedRowsTiny(f, s)
	}
	w := max(12, f.Block-4)
	ruleStyle := t.Border.Inherit(t.Band)
	if !hasSurface(t.Band) && t.Border.Render("─") == "─" {
		ruleStyle = t.Faint
	}

	rows := []string{
		ruleStyle.Render(strings.Repeat("─", w)),
		t.Ink.Bold(true).Inherit(t.Band).Render(fit(c.Heading, w)),
	}

	totalTurns := s.Conversation.Turns + s.ThisWeek.Turns + s.LastWeek.Turns
	anyMeasured := s.Conversation.measured() || s.ThisWeek.measured() || s.LastWeek.measured()

	if totalTurns == 0 && !anyMeasured {
		rows = append(rows, wrapStyled(c.Empty, w, t.Dim.Inherit(t.Band))...)
		return rows
	}

	rows = append(rows, wrapStyled(c.EstimateNote, w, t.Faint.Inherit(t.Band))...)
	if !anyMeasured {
		rows = append(rows, bulletLines("· ", t.Faint.Inherit(t.Band), t.Dim.Inherit(t.Band), c.NotMeasured, w)...)
		return rows
	}

	multiProvider := usedMultiProvider(s)
	spans := []struct {
		title      string
		span       UsedSpan
		tone       lipgloss.Style
		gap        bool
		weeklyOnly bool
	}{
		{c.Conversation, s.Conversation, t.Accent, true, false},
		{c.ThisWeek, s.ThisWeek, t.Tool, true, true},
		{c.LastWeek, s.LastWeek, t.Dim, false, true},
	}

	labelWidth := 0
	spanEntries := make([][]usedPlanEntry, len(spans))
	for i, sp := range spans {
		if !sp.span.measured() {
			continue
		}
		entries := usedSpanEntries(sp.span.Plan, sp.weeklyOnly)
		spanEntries[i] = entries
		for _, e := range entries {
			labelWidth = max(labelWidth, ansi.StringWidth(usedEntryLabel(f, e, multiProvider)))
		}
	}
	labelWidth = min(labelWidth, max(8, w/2))

	airy := f.Height >= 30
	for i, sp := range spans {
		if airy && sp.gap {
			rows = append(rows, "")
		}
		switch {
		case sp.span.measured():
			rows = append(rows, usedSpanHeading(f, sp.title, usedPartialNote(f, sp.span), w))
			for _, e := range spanEntries[i] {
				lbl := usedEntryLabel(f, e, multiProvider)
				rows = append(rows, usedWindowRow(f, lbl, labelWidth, e, sp.tone, w))
			}
		case sp.span.Turns > 0:
			rows = append(rows, usedSpanHeading(f, sp.title, c.SpanNotMeasured, w))
		default:
			rows = append(rows, usedSpanHeading(f, sp.title, c.SpanNone, w))
		}
	}

	if s.Elsewhere {
		if airy {
			rows = append(rows, "")
		}
		rows = append(rows, bulletLines("· ", t.Info.Inherit(t.Band), t.Dim.Inherit(t.Band), c.Elsewhere, w)...)
	}
	return rows
}

func usedRowsTiny(f Frame, s UsedState) []string {
	c, t := f.Copy.Used, f.Theme
	totalTurns := s.Conversation.Turns + s.ThisWeek.Turns + s.LastWeek.Turns
	anyMeasured := s.Conversation.measured() || s.ThisWeek.measured() || s.LastWeek.measured()
	if totalTurns == 0 && !anyMeasured {
		return []string{t.Dim.Render(fit(c.Heading+": "+c.TinyEmpty, f.Width))}
	}
	if !anyMeasured {
		return []string{t.Dim.Render(fit(c.Heading+": "+c.TinyNotMeasured, f.Width))}
	}
	convText := usedTinySpanText(s.Conversation, c, false)
	weekText := usedTinySpanText(s.ThisWeek, c, true)
	summary := c.Conversation + " " + convText + " · " + c.ThisWeek + " " + weekText
	if ansi.StringWidth(summary) > f.Width {
		switch {
		case !s.Conversation.measured() && s.ThisWeek.measured():
			summary = c.ThisWeek + " " + weekText
		case s.Conversation.measured() && !s.ThisWeek.measured():
			summary = c.Conversation + " " + convText
		}
	}
	return []string{
		t.Ink.Bold(true).Render(fit(c.Heading, f.Width)),
		t.Dim.Render(fit(summary, f.Width)),
	}
}

func usedTinySpanText(u UsedSpan, c UsedLabels, weeklyOnly bool) string {
	switch {
	case u.measured():
		pct, ok := pickTinyPlanShare(u.Plan, weeklyOnly)
		if !ok {
			return c.NoWeekly
		}
		text := usedShareText(pct, c)
		if u.partial() {
			text += " (" + c.TinyPartial + ")"
		}
		return text
	case u.Turns > 0:
		return c.SpanNotMeasured
	default:
		return c.SpanNone
	}
}

func pickTinyPlanShare(plans []p.PlanShare, weeklyOnly bool) (float64, bool) {
	for _, ps := range plans {
		if ps.Window == "seven_day" {
			return ps.EstimatedUsedPercent, true
		}
	}
	if weeklyOnly || len(plans) == 0 {
		return 0, false
	}
	return plans[0].EstimatedUsedPercent, true
}

func usedMultiProvider(s UsedState) bool {
	seen := ""
	for _, sp := range []UsedSpan{s.Conversation, s.ThisWeek, s.LastWeek} {
		for _, ps := range sp.Plan {
			if ps.Provider == "" {
				continue
			}
			if seen == "" {
				seen = ps.Provider
			} else if seen != ps.Provider {
				return true
			}
		}
	}
	return false
}

func usedSpanEntries(plans []p.PlanShare, weeklyOnly bool) []usedPlanEntry {
	sorted := sortUsedPlans(plans)
	if !weeklyOnly {
		out := make([]usedPlanEntry, 0, len(sorted))
		for _, ps := range sorted {
			out = append(out, usedPlanEntry{
				provider: ps.Provider,
				window:   ps.Window,
				pct:      ps.EstimatedUsedPercent,
				hasValue: true,
			})
		}
		return out
	}

	var providers []string
	weeklySum := map[string]float64{}
	hasWeekly := map[string]bool{}
	for _, ps := range sorted {
		if !slices.Contains(providers, ps.Provider) {
			providers = append(providers, ps.Provider)
		}
		if ps.Window == "seven_day" {
			weeklySum[ps.Provider] += ps.EstimatedUsedPercent
			hasWeekly[ps.Provider] = true
		}
	}
	out := make([]usedPlanEntry, 0, len(providers))
	for _, prov := range providers {
		out = append(out, usedPlanEntry{
			provider: prov,
			window:   "seven_day",
			pct:      weeklySum[prov],
			hasValue: hasWeekly[prov],
		})
	}
	return out
}

func sortUsedPlans(plans []p.PlanShare) []p.PlanShare {
	out := slices.Clone(plans)
	rank := func(win string) int {
		switch win {
		case "five_hour":
			return 0
		case "seven_day":
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(out, func(a, b p.PlanShare) int {
		return cmp.Or(
			cmp.Compare(a.Provider, b.Provider),
			cmp.Compare(rank(a.Window), rank(b.Window)),
			cmp.Compare(a.Window, b.Window),
		)
	})
	return out
}

func usedEntryLabel(f Frame, e usedPlanEntry, includeProvider bool) string {
	if !e.hasValue {
		if includeProvider && e.provider != "" {
			return planName(e.provider, f.Copy.Footer.Plan)
		}
		return ""
	}
	win := strings.ReplaceAll(oneLine(e.window), "_", " ")
	switch e.window {
	case "five_hour":
		win = f.Copy.Usage.FiveHour
	case "seven_day":
		win = f.Copy.Usage.Weekly
	}
	if !includeProvider || e.provider == "" {
		return win
	}
	return planName(e.provider, f.Copy.Footer.Plan) + " " + win
}

func usedPartialNote(f Frame, u UsedSpan) string {
	if !u.partial() {
		return ""
	}
	if f.Copy.Usage.Korean {
		return fmt.Sprintf(f.Copy.Used.Partial, u.Turns, u.Measured)
	}
	return fmt.Sprintf(f.Copy.Used.Partial, u.Measured, u.Turns)
}

func usedSpanHeading(f Frame, title, note string, width int) string {
	t := f.Theme
	head := "  " + t.Ink.Bold(true).Inherit(t.Band).Render(title)
	if note != "" {
		head += t.Faint.Inherit(t.Band).Render(" · ") + t.Dim.Inherit(t.Band).Render(note)
	}
	return ansi.Truncate(head, width, "…")
}

func usedWindowRow(f Frame, slotLabel string, labelWidth int, entry usedPlanEntry, barTone lipgloss.Style, width int) string {
	c, t := f.Copy.Used, f.Theme
	if !entry.hasValue {
		if slotLabel == "" {
			return ansi.Truncate("    "+t.Faint.Inherit(t.Band).Render(c.NoWeekly), width, "…")
		}
		slot := fit(slotLabel, labelWidth)
		pad := strings.Repeat(" ", max(0, labelWidth-ansi.StringWidth(slot)))
		return ansi.Truncate("    "+t.Dim.Inherit(t.Band).Render(slot)+t.Band.Render(pad+"  ")+t.Faint.Inherit(t.Band).Render(c.NoWeekly), width, "…")
	}
	slot := fit(slotLabel, labelWidth)
	pad := strings.Repeat(" ", max(0, labelWidth-ansi.StringWidth(slot)))
	label := "    " + t.Dim.Inherit(t.Band).Render(slot) + t.Band.Render(pad+"  ")
	bar := usedShareBar(entry.pct, barTone, t.Faint, t.Band)
	val := t.Ink.Inherit(t.Band).Render(usedShareText(entry.pct, c))
	return ansi.Truncate(label+bar+t.Band.Render("  ")+val, width, "…")
}

func usedShareBar(pct float64, tone, faint, surface lipgloss.Style) string {
	const cells = 8
	if pct <= 0 {
		return tone.Inherit(surface).Render("▒") + faint.Inherit(surface).Render(strings.Repeat("░", cells-1))
	}
	clamped := min(100.0, pct)
	scaled := clamped / 100.0 * cells
	full := int(scaled)
	partial := 0
	if full < cells && (scaled-float64(full) >= 0.25 || full == 0) {
		partial = 1
	}
	empty := max(0, cells-full-partial)
	var b strings.Builder
	if full > 0 {
		b.WriteString(tone.Inherit(surface).Render(strings.Repeat("█", full)))
	}
	if partial > 0 {
		b.WriteString(tone.Inherit(surface).Render("▒"))
	}
	if empty > 0 {
		b.WriteString(faint.Inherit(surface).Render(strings.Repeat("░", empty)))
	}
	return b.String()
}

func usedShareText(pct float64, c UsedLabels) string {
	if pct < 1 {
		return c.UnderOne
	}
	return fmt.Sprintf(c.AboutPercent, int(math.Round(pct)))
}
