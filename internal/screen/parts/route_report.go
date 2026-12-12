package parts

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

const (
	RouteWhyPlanLow     = "plan_low"
	RouteWhyPlanStopped = "plan_stopped"
	RouteWhySignedOut   = "signed_out"
	RouteWhyBothStopped = "both_stopped"
	RouteWhyRetried     = "retried"
)

const (
	RouteChoiceWaitForReset = "wait_for_reset"
	RouteChoiceUseOther     = "use_other"
	RouteChoiceSignIn       = "sign_in"
	RouteChoiceChangePlan   = "change_plan"
	RouteChoiceTryLater     = "try_later"
)

type RouteReport struct {
	Asked   string
	Ran     string
	Model   string
	Why     string
	Retries int
	ResetAt string
	Choices []string
}

const maxRouteReportChoices = 3

func RouteReportNote(f Frame, r RouteReport) []string {
	why := strings.ToLower(strings.TrimSpace(r.Why))
	if why == "" {
		return nil
	}
	c, t := f.Copy.RouteReport, f.Theme
	sentence := routeReportSentence(c, r, why)
	choices := routeReportChoices(c, r)
	mark, markStyle, textStyle, arrowStyle := routeReportStyle(r, why, t)

	if f.Size == Tiny {
		return routeReportTiny(f, mark, markStyle, textStyle, arrowStyle, sentence, choices)
	}

	w := min(f.Prose, max(12, f.Width-2))
	inner := max(8, w-4)
	lines := strings.Split(ansi.Wrap(sentence, inner, ""), "\n")
	rows := make([]string, 0, len(lines)+len(choices))
	for i, line := range lines {
		if i == 0 {
			rows = append(rows, "  "+markStyle.Render(mark)+textStyle.Render(line))
		} else {
			rows = append(rows, "    "+textStyle.Render(line))
		}
	}

	choiceInner := max(8, w-6)
	for _, ch := range choices {
		chLines := strings.Split(ansi.Wrap(ch, choiceInner, ""), "\n")
		for i, line := range chLines {
			if i == 0 {
				rows = append(rows, "    "+arrowStyle.Render("→ ")+t.Dim.Render(line))
			} else {
				rows = append(rows, "      "+t.Dim.Render(line))
			}
		}
	}
	return rows
}

func routeReportStyle(r RouteReport, why string, t theme.Theme) (mark string, markStyle, textStyle, arrowStyle lipgloss.Style) {
	ran := resolvePlanDisplay(r.Ran)
	if ran == "" || why == RouteWhyRetried || why == RouteWhyBothStopped {
		return "! ", t.Warn, t.Ink, t.Warn
	}
	return "· ", t.Info, t.Dim, t.Info
}

func routeReportSentence(c RouteReportLabels, r RouteReport, why string) string {
	asked := resolvePlanDisplay(r.Asked)
	ran := resolvePlanDisplay(r.Ran)
	model := oneLine(r.Model)
	askedTarget := planWithModel(asked, model)
	ranTarget := planWithModel(ran, model)

	switch why {
	case RouteWhyPlanLow:
		if ran != "" {
			if asked != "" {
				return fmt.Sprintf(c.PlanLowMoved, asked, ranTarget)
			}
			return fmt.Sprintf(c.PlanLowMovedOnly, ranTarget)
		}
		if askedTarget != "" {
			return fmt.Sprintf(c.PlanLowStopped, askedTarget)
		}
		return c.PlanLowStoppedPlain

	case RouteWhyPlanStopped:
		if ran != "" {
			if asked != "" {
				return fmt.Sprintf(c.PlanStoppedMoved, asked, ranTarget)
			}
			return fmt.Sprintf(c.PlanStoppedMovedOnly, ranTarget)
		}
		if askedTarget != "" {
			return fmt.Sprintf(c.PlanStoppedHalted, askedTarget)
		}
		return c.PlanStoppedHaltedPlain

	case RouteWhySignedOut:
		if ran != "" {
			if asked != "" {
				return fmt.Sprintf(c.SignedOutMoved, asked, ranTarget)
			}
			return fmt.Sprintf(c.SignedOutMovedOnly, ranTarget)
		}
		if asked != "" {
			return fmt.Sprintf(c.SignedOutAsked, askedTarget)
		}
		if model != "" {
			return fmt.Sprintf(c.SignedOutModel, model)
		}
		return c.SignedOutNone

	case RouteWhyBothStopped:
		if askedTarget != "" {
			return fmt.Sprintf(c.BothStoppedAsked, askedTarget)
		}
		return c.BothStoppedPlain

	case RouteWhyRetried:
		target := ranTarget
		if ran == "" {
			target = askedTarget
		}
		if target != "" {
			switch {
			case r.Retries == 1:
				return fmt.Sprintf(c.RetriedOnceOn, target)
			case r.Retries > 1:
				return fmt.Sprintf(c.RetriedManyOn, target, r.Retries)
			default:
				return fmt.Sprintf(c.RetriedOn, target)
			}
		}
		switch {
		case r.Retries == 1:
			return c.RetriedOnce
		case r.Retries > 1:
			return fmt.Sprintf(c.RetriedMany, r.Retries)
		default:
			return c.RetriedPlain
		}

	default:
		if ranTarget != "" {
			return fmt.Sprintf(c.FallbackRan, ranTarget)
		}
		return c.FallbackStopped
	}
}

func routeReportChoices(c RouteReportLabels, r RouteReport) []string {
	resetAt := oneLine(r.ResetAt)
	var seen []string
	var out []string
	for _, raw := range r.Choices {
		key := strings.ToLower(strings.TrimSpace(raw))
		if key == "" || slices.Contains(seen, key) {
			continue
		}
		var text string
		switch key {
		case RouteChoiceWaitForReset:
			if resetAt != "" {
				text = fmt.Sprintf(c.ChoiceWaitAt, resetAt)
			} else {
				text = c.ChoiceWait
			}
		case RouteChoiceUseOther:
			text = c.ChoiceUseOther
		case RouteChoiceSignIn:
			text = c.ChoiceSignIn
		case RouteChoiceChangePlan:
			text = c.ChoiceChangePlan
		case RouteChoiceTryLater:
			text = c.ChoiceTryLater
		default:
			continue
		}
		seen = append(seen, key)
		out = append(out, text)
		if len(out) == maxRouteReportChoices {
			break
		}
	}
	return out
}

func planWithModel(plan, model string) string {
	switch {
	case plan != "" && model != "":
		return plan + " (" + model + ")"
	case plan != "":
		return plan
	default:
		return model
	}
}

func routeReportTiny(f Frame, mark string, markStyle, textStyle, arrowStyle lipgloss.Style, sentence string, choices []string) []string {
	inner := max(1, f.Width-2)
	rows := []string{markStyle.Render(mark) + textStyle.Render(fitTrim(sentence, inner))}
	if len(choices) > 0 {
		rows = append(rows, arrowStyle.Render("→ ")+f.Theme.Dim.Render(fitTrim(choices[0], inner)))
	}
	return rows
}
