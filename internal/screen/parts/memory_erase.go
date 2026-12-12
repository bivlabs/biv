package parts

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

type MemoryErasePhase uint8

const (
	MemoryErasePreviewPhase MemoryErasePhase = iota
	MemoryEraseArmedPhase
	MemoryEraseOutcomePhase
)

type MemoryEraseState struct {
	Phase    MemoryErasePhase
	Scope    string
	Preview  p.MemoryErasePreview
	Notes    []p.MemoryControlNote
	Selected int
	Outcome  p.MemoryEraseOutcome
	Now      time.Time
}

func (c MemoryEraseLabels) ScopeLabel(scope string) string {
	switch scope {
	case "user":
		return c.ScopeUser
	case "workspace":
		return c.ScopeFolder
	case "all":
		return c.ScopeAll
	default:
		return c.ScopeDefault
	}
}

func (c MemoryEraseLabels) StopReason(code string) string {
	switch code {
	case "":
		return ""
	case "scope_changed":
		return c.StopScopeChanged
	case "expired":
		return c.StopExpired
	case "unconfirmed":
		return c.StopUnconfirmed
	default:
		return c.StopUnexpected
	}
}

func (f Frame) memoryEraseExpiry(expiresAt, now time.Time) (text string, expired bool) {
	if expiresAt.IsZero() {
		return "", false
	}
	if !now.IsZero() && !expiresAt.After(now) {
		return f.Copy.MemoryErase.Expired, true
	}
	at := expiresAt
	if !now.IsZero() {
		at = expiresAt.In(now.Location())
	}
	return fmt.Sprintf(f.Copy.MemoryErase.ConfirmBy, at.Format("15:04")), false
}

func (f Frame) MemoryEraseCard(s MemoryEraseState, height int) ([]string, int) {
	c, t := f.Copy.MemoryErase, f.Theme
	if f.Size == Tiny {
		return f.memoryEraseTiny(s), 0
	}
	if s.Phase == MemoryEraseOutcomePhase {
		return f.memoryEraseOutcomeCard(s, height)
	}

	w := max(1, f.Block-4)
	scope := c.ScopeLabel(s.Scope)

	esc := f.EscHint(c.CancelEsc)
	action, moves := c.SelectAction, c.MoveHint+"  "+esc
	if s.Phase == MemoryEraseArmedPhase {
		action, moves = c.ConfirmAction, f.EscHint(c.BackEsc)
	}
	keysLine := t.Pill(action, true) + t.Dim.Inherit(t.Band).Render("  "+moves)
	hint := keysLine
	hintRows := 1
	if expiry, expired := f.memoryEraseExpiry(s.Preview.ExpiresAt, s.Now); expiry != "" {
		status := t.Faint.Inherit(t.Band).Render(expiry)
		if expired {
			status = t.Warn.Bold(true).Inherit(t.Band).Render("! " + expiry)
		}
		hint = status + "\n" + keysLine
		hintRows = 2
	}

	room := max(4, height-3-hintRows)

	warnLines := wrapStyled(c.Irreversible, w, t.Bad.Bold(true).Inherit(t.Band))

	var impactLines []string
	if s.Preview.Affected > 0 {
		impactLines = append(impactLines, bulletLines("· ", t.Info.Inherit(t.Band), t.Dim.Inherit(t.Band), formatCount(c.Affected, s.Preview.Affected), w)...)
	}
	if s.Preview.Unreachable > 0 {
		impactLines = append(impactLines, bulletLines("! ", t.Warn.Bold(true).Inherit(t.Band), t.Warn.Inherit(t.Band), formatCount(c.Unreachable, s.Preview.Unreachable), w)...)
	}
	if len(s.Preview.Unsupported) > 0 {
		impactLines = append(impactLines, bulletLines("! ", t.Warn.Bold(true).Inherit(t.Band), t.Warn.Inherit(t.Band), formatCount(c.Unsupported, len(s.Preview.Unsupported)), w)...)
	}

	selected := 0
	if s.Phase == MemoryErasePreviewPhase && s.Selected != 0 {
		selected = 1
	}
	choiceLines := []string{
		f.memoryEraseOption(c.EraseChoice, selected == 0, w),
		f.memoryEraseOption(c.CancelChoice, selected == 1, w),
	}

	notesHeading := ""
	if len(s.Preview.Keys) > 0 {
		notesHeading = t.Ink.Bold(true).Inherit(t.Band).Render(formatCount(c.NotesHeading, len(s.Preview.Keys)))
	}
	fixed := len(warnLines) + len(impactLines) + len(choiceLines)
	if notesHeading != "" {
		fixed++
	}

	spacers := 0
	wantWarnGap := notesHeading != "" || len(impactLines) > 0
	wantImpactGap := notesHeading != "" && len(impactLines) > 0
	wantChoiceGap := true
	minNotes := min(len(s.Preview.Keys), 2)
	if fixed+minNotes+3 <= room {
		spacers = 3
	} else if fixed+minNotes+2 <= room {
		spacers = 2
	} else if fixed+minNotes+1 <= room {
		spacers = 1
	}
	useChoiceGap := wantChoiceGap && spacers >= 1
	useWarnGap := wantWarnGap && spacers >= 2
	useImpactGap := wantImpactGap && spacers >= 3

	usedFixed := fixed
	if useChoiceGap {
		usedFixed++
	}
	if useWarnGap {
		usedFixed++
	}
	if useImpactGap {
		usedFixed++
	}
	noteBudget := max(0, room-usedFixed)
	noteLines := f.memoryEraseNoteLines(s.Preview.Keys, s.Notes, noteBudget, w)

	var body []string
	body = append(body, warnLines...)
	if useWarnGap {
		body = append(body, "")
	}
	if notesHeading != "" {
		body = append(body, notesHeading)
		body = append(body, noteLines...)
	}
	if useImpactGap {
		body = append(body, "")
	}
	body = append(body, impactLines...)
	if useChoiceGap {
		body = append(body, "")
	}
	focus := len(body) + selected
	body = append(body, choiceLines...)

	return f.Card(c.Title, scope, hint, body, focus, max(4, height), t.Bad)
}

func (f Frame) memoryEraseOutcomeCard(s MemoryEraseState, height int) ([]string, int) {
	c, t := f.Copy.MemoryErase, f.Theme
	w := max(1, f.Block-4)
	scope := c.ScopeLabel(s.Scope)

	stopped := s.Outcome.Stopped != "" || len(s.Outcome.Remaining) > 0
	title, tone := c.DoneTitle, t.OK
	if stopped {
		title, tone = c.StoppedTitle, t.Warn
	}

	var body []string
	if n := len(s.Outcome.Erased); n > 0 {
		body = append(body, bulletLines("✓ ", t.OK.Bold(true).Inherit(t.Band), t.Ink.Inherit(t.Band), formatCount(c.ErasedCount, n), w)...)
	} else {
		body = append(body, bulletLines("· ", t.Dim.Inherit(t.Band), t.Dim.Inherit(t.Band), c.ErasedNone, w)...)
	}
	if n := len(s.Outcome.Remaining); n > 0 {
		body = append(body, bulletLines("! ", t.Warn.Bold(true).Inherit(t.Band), t.Ink.Inherit(t.Band), formatCount(c.RemainingCount, n), w)...)
	}
	if reason := c.StopReason(s.Outcome.Stopped); reason != "" {
		body = append(body, "")
		body = append(body, wrapStyled(reason, w, t.Dim.Inherit(t.Band))...)
	}

	hint := t.Pill(c.CloseAction, true) + t.Dim.Inherit(t.Band).Render("  "+f.EscHint(c.CloseEsc))
	return f.Card(title, scope, hint, body, 0, max(4, height), tone)
}

func (f Frame) memoryEraseTiny(s MemoryEraseState) []string {
	c, t := f.Copy.MemoryErase, f.Theme
	switch s.Phase {
	case MemoryEraseOutcomePhase:
		title, tone := c.DoneTitle, t.OK
		if s.Outcome.Stopped != "" || len(s.Outcome.Remaining) > 0 {
			title, tone = c.StoppedTitle, t.Warn
		}
		summary := c.ErasedNone
		if n := len(s.Outcome.Erased); n > 0 {
			summary = formatCount(c.ErasedCount, n)
		}
		return []string{
			tone.Bold(true).Render(fit(title, f.Width)),
			t.Dim.Render(fit(summary+" · "+f.EscHint(c.CloseEsc), f.Width)),
		}
	case MemoryEraseArmedPhase:
		return []string{
			t.Bad.Bold(true).Render(fit("! "+c.Title, f.Width)),
			t.Dim.Render(fit(c.ConfirmAction+" · "+f.EscHint(c.BackEsc), f.Width)),
		}
	default:
		choice := c.EraseChoice
		if s.Selected != 0 {
			choice = c.CancelChoice
		}
		return []string{
			t.Bad.Bold(true).Render(fit("! "+c.Title, f.Width)),
			t.Dim.Render(fit("▸ "+choice+" · "+c.SelectAction+" · "+f.EscHint(c.CancelEsc), f.Width)),
		}
	}
}

func (f Frame) MemoryEraseFooter(s MemoryEraseState, now time.Time) string {
	c := f.Copy.MemoryErase
	switch s.Phase {
	case MemoryEraseOutcomePhase:
		status := c.StatusDone
		if s.Outcome.Stopped != "" || len(s.Outcome.Remaining) > 0 {
			status = c.StatusStopped
		}
		return f.GateFooter(status, f.EscHint(c.CloseEsc), now)
	case MemoryEraseArmedPhase:
		return f.GateFooter(c.StatusConfirm, c.FooterConfirm+" · "+f.EscHint(c.BackEsc), now)
	default:
		keys := c.FooterErase + " · " + f.EscHint(c.CancelEsc)
		if s.Selected != 0 {
			keys = c.FooterCancel
			if f.ControlActive && f.Copy.StopControl != "" {
				keys += " · " + f.Copy.StopControl
			}
		}
		return f.GateFooter(c.StatusConfirm, keys, now)
	}
}

func (f Frame) memoryEraseOption(label string, selected bool, width int) string {
	t := f.Theme
	surface, ink, bullet := t.Band, t.Ink, t.Ink
	lead := "  ○ "
	if selected {
		surface, ink, bullet = t.Sel, t.Ink.Bold(true), t.Accent.Bold(true)
		lead = "▸ ● "
	}
	line := bullet.Inherit(surface).Render(lead) + ink.Inherit(surface).Render(label)
	return line + surface.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(line))))
}

func (f Frame) memoryEraseNoteLines(keys []p.MemoryControlKey, notes []p.MemoryControlNote, budget, width int) []string {
	if len(keys) == 0 || budget <= 0 {
		return nil
	}
	c, t := f.Copy.MemoryErase, f.Theme
	byKey := make(map[p.MemoryControlKey]string, len(notes))
	for _, n := range notes {
		if text := oneLine(n.Content); text != "" && !n.Forgotten {
			byKey[n.MemoryControlKey] = text
		}
	}
	limit := len(keys)
	more := 0
	if limit > budget {
		if budget == 1 {
			limit, more = 0, len(keys)
		} else {
			limit = budget - 1
			more = len(keys) - limit
		}
	}
	const prefix = "  · "
	textWidth := max(1, width-ansi.StringWidth(prefix))
	var rows []string
	for _, k := range keys[:limit] {
		text := byKey[k]
		if text == "" {
			text = c.UntitledNote
		}
		rows = append(rows, t.Faint.Inherit(t.Band).Render(prefix)+t.Ink.Inherit(t.Band).Render(fit(text, textWidth)))
	}
	if more > 0 {
		rows = append(rows, t.Dim.Inherit(t.Band).Render(fit(prefix+formatCount(c.MoreNotes, more), width)))
	}
	return rows
}

func wrapStyled(text string, width int, style lipgloss.Style) []string {
	lines := strings.Split(ansi.Wrap(oneLine(text), max(1, width), ""), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, style.Render(line))
	}
	return out
}

func bulletLines(mark string, markStyle, textStyle lipgloss.Style, text string, width int) []string {
	mw := ansi.StringWidth(mark)
	lines := strings.Split(ansi.Wrap(oneLine(text), max(1, width-mw), ""), "\n")
	indent := strings.Repeat(" ", mw)
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if i == 0 {
			out = append(out, markStyle.Render(mark)+textStyle.Render(line))
		} else {
			out = append(out, textStyle.Render(indent+line))
		}
	}
	return out
}
