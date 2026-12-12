package parts

import (
	"fmt"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

type RouteNotice struct {
	Provider string
	Reason   string
}

type PlanAccount struct {
	Provider string
	Label    string
	State    p.SignIn
}

func RouteNoticeLine(f Frame, n RouteNotice) string {
	to := resolvePlanDisplay(n.Provider)
	if to == "" {
		return ""
	}
	q := f.Copy.Quiet
	var msg string
	switch strings.ToLower(strings.TrimSpace(n.Reason)) {
	case "asked":
		msg = fmt.Sprintf(q.RouteAsked, to)
	case "limit":
		msg = fmt.Sprintf(q.RouteLimit, to)
		if q.RouteLimitShort != "" && ansi.StringWidth(msg) > quietInnerWidth(f, "· ") {
			msg = fmt.Sprintf(q.RouteLimitShort, to)
		}
	default:
		msg = fmt.Sprintf(q.RouteDefault, to)
	}
	return quietLine(f, "· ", f.Theme.Info, msg)
}

func AccountChoiceRow(f Frame, a PlanAccount, text string, selected bool) string {
	rowText := oneLine(text)
	if rowText == "" {
		rowText = resolvePlanDisplay(a.Provider)
		if rowText == "" {
			rowText = f.Copy.Footer.Plan
		}
	}
	switch a.State {
	case p.SignedOut:
		return SignInAccountRow(f, rowText, "", selected)
	case p.Expired:
		return SignInAccountRow(f, rowText, a.Label, selected) + "  " + f.Theme.Warn.Render("! "+f.Copy.Quiet.AccountExpired)
	default:
		return SignInAccountRow(f, rowText, a.Label, selected)
	}
}

func PlanWithAccount(f Frame, plan, account string) string {
	heading := f.Theme.Ink.Bold(true).Render(plan)
	if label := oneLine(account); label != "" {
		heading += f.Theme.Dim.Render("  " + label)
	}
	return heading
}

func SignInAccountRow(f Frame, text, account string, selected bool) string {
	t := f.Theme
	label := oneLine(account)
	if selected {
		line := t.Accent.Bold(true).Render("▸ ● " + text)
		if label != "" {
			line += t.Dim.Render(" · " + label)
		}
		return line
	}
	line := t.Dim.Render("  ○ " + text)
	if label != "" {
		line += t.Faint.Render(" · " + label)
	}
	return line
}

func resolvePlanDisplay(provider string) string {
	clean := oneLine(provider)
	if clean == "" {
		return ""
	}
	return planName(strings.ToLower(clean), clean)
}

func quietInnerWidth(f Frame, mark string) int {
	if f.Size == Tiny {
		return max(1, f.Width-ansi.StringWidth(mark))
	}
	return max(1, min(f.Prose, f.Width)-4)
}

func quietLine(f Frame, mark string, markStyle interface{ Render(...string) string }, msg string) string {
	t := f.Theme
	inner := quietInnerWidth(f, mark)
	if f.Size == Tiny {
		return markStyle.Render(mark) + t.Dim.Render(fit(msg, inner))
	}
	return "  " + markStyle.Render(mark) + t.Dim.Render(fit(msg, inner))
}
