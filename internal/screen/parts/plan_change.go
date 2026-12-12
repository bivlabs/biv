package parts

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

type PlanChangeState struct {
	Provider   string
	Address    string
	Copied     bool
	CopyFailed bool
}

func PlanChangeCard(f Frame, s PlanChangeState) []string {
	c, t := f.Copy.PlanChange, f.Theme
	plan := resolvePlanDisplay(s.Provider)
	title := c.TitleFallback
	bodyIntro := c.BodyFallback
	if plan != "" {
		title = fmt.Sprintf(c.Title, plan)
		bodyIntro = fmt.Sprintf(c.Body, plan)
	}
	addr := cleanPlanAddress(s.Address)

	if f.Size == Tiny {
		return planChangeTiny(f, title, addr, s.Copied)
	}

	w := max(12, f.Block-4)
	var body []string
	body = append(body, wrapStyled(bodyIntro, w, t.Ink.Inherit(t.Band))...)

	closeHint := f.EscHint(f.Copy.Usage.Close)
	hint := t.Dim.Inherit(t.Band).Render(closeHint)

	if addr != "" {
		body = append(body, "")
		switch {
		case s.Copied:
			body = append(body, bulletLines("✓ ", t.OK.Bold(true).Inherit(t.Band), t.Ink.Inherit(t.Band), c.Copied, w)...)
			hint = t.Pill(c.CopyAgain, false) + t.Dim.Inherit(t.Band).Render("  "+closeHint)
		case s.CopyFailed:
			body = append(body, bulletLines("! ", t.Warn.Bold(true).Inherit(t.Band), t.Dim.Inherit(t.Band), c.CopyFailed, w)...)
			hint = t.Pill(c.CopyKey, true) + t.Dim.Inherit(t.Band).Render("  "+closeHint)
		default:
			body = append(body, wrapStyled(c.CopyPrompt, w, t.Dim.Inherit(t.Band))...)
			hint = t.Pill(c.CopyKey, true) + t.Dim.Inherit(t.Band).Render("  "+closeHint)
		}
		for row := range strings.SplitSeq(ansi.Hardwrap(addr, max(8, w-2), true), "\n") {
			styled := t.Info.Inherit(t.Band).Render(row)
			if strings.HasPrefix(addr, "https://") {
				styled = t.Link(addr, styled)
			}
			body = append(body, "  "+styled)
		}
	}

	height := max(6, min(f.Height-4, len(body)+4))
	card, _ := f.Card(title, f.Copy.Footer.Plan, hint, body, 0, height, t.Accent)
	return card
}

func planChangeTiny(f Frame, title, addr string, copied bool) []string {
	c, t := f.Copy.PlanChange, f.Theme
	row1 := t.Accent.Bold(true).Render(fit(title, f.Width))
	if addr == "" {
		return []string{row1, t.Dim.Render(fit(f.EscHint(f.Copy.Usage.Close), f.Width))}
	}
	action := c.TinyCopy
	actionStyle := t.Dim
	if copied {
		action = "✓ " + c.TinyCopied
		actionStyle = t.OK
	}
	tail := " · " + action
	room := f.Width - ansi.StringWidth(tail)
	if room < 12 {
		return []string{row1, actionStyle.Render(fit(action, f.Width))}
	}
	row2 := t.Info.Render(fit(addr, room)) + t.Faint.Render(" · ") + actionStyle.Render(action)
	return []string{row1, row2}
}

func cleanPlanAddress(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.IndexFunc(s, unicode.IsControl) != -1 {
		return ""
	}
	return s
}
