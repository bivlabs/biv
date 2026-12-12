package parts

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

func planName(provider, fallback string) string {
	switch provider {
	case "openai":
		return "ChatGPT"
	case "anthropic":
		return "Claude"
	default:
		return fallback
	}
}

func remainingShare(w p.QuotaWindow, now time.Time) (float64, bool) {
	left := 100 - w.UsedPercent
	if w.RemainingPercent != nil {
		left = *w.RemainingPercent
	}
	return left, left >= 0 && left <= 100 && (w.ResetsAt == nil || w.ResetsAt.After(now))
}

func tightestWindow(windows []p.QuotaWindow, now time.Time) (int, float64) {
	index, percent := -1, 0.0
	for i, w := range windows {
		if left, fresh := remainingShare(w, now); fresh && (index < 0 || left < percent) {
			index, percent = i, left
		}
	}
	return index, percent
}

func displayedShare(left float64) int { return int(left) }

func (c EvidenceLabels) PlanUsage(u p.PlanUsage, wide bool) (line, caveat string) {
	name := planName(u.Provider, "")
	after := make([]p.QuotaWindow, len(u.Windows))
	for i, w := range u.Windows {
		after[i] = p.QuotaWindow{UsedPercent: w.AfterUsedPercent}
	}
	i, left := tightestWindow(after, time.Time{})
	if i < 0 || name == "" {
		return "", ""
	}
	before, valid := remainingShare(p.QuotaWindow{UsedPercent: u.Windows[i].BeforeUsedPercent}, time.Time{})
	if !valid || before < left || u.Windows[i].ResetsAt.IsZero() {
		return "", ""
	}
	from, to := displayedShare(before), displayedShare(left)
	var change string
	if estimate := u.Windows[i].EstimatedUsedPercent; estimate != nil {
		format, underOne := c.UsageEstimate, c.UsageEstimateUnderOne
		if wide {
			format, underOne = c.UsageEstimateWide, c.UsageEstimateUnderOneWide
		}
		share := underOne
		if *estimate >= 1 {
			share = fmt.Sprintf(format, int(math.Round(*estimate)))
		}
		change = fmt.Sprintf("%s %d%% → %d%% · %s", name, from, to, share)
	} else if from == to {
		change = fmt.Sprintf(c.UsageUnderOne, name, from, to)
	} else {
		change = fmt.Sprintf(c.UsageUsed, name, from, to, from-to)
	}
	if u.Elsewhere != nil {
		caveat = c.UsageCaveat
	}
	return c.UsageLabel + "  " + change, caveat
}

func ResetTime(c Copy, reset, now time.Time) string {
	if reset.IsZero() {
		return ""
	}
	at := reset.In(now.Location())
	hour := at.Format("15:04")
	if at.Minute() == 0 {
		hour = fmt.Sprintf(c.Footer.Hour, at.Hour())
	}
	if now.Year() == at.Year() && now.YearDay() == at.YearDay() {
		return hour
	}
	day := at.Format("Mon")
	if c.Usage.Korean {
		day = [...]string{"일요일", "월요일", "화요일", "수요일", "목요일", "금요일", "토요일"}[at.Weekday()]
	}
	return day + " " + hour
}

func (f Frame) resetTime(reset, now time.Time) string {
	return ResetTime(f.Copy, reset, now)
}

type UsageLabels struct {
	Title, Active, Resting, FiveHour, Weekly, Missing, Close string
	Korean                                                   bool
}

func UsagePlans(auth []p.AuthState, windows []p.QuotaWindow, now time.Time) []string {
	var plans []string
	for _, a := range auth {
		if a.State == p.SignedIn {
			plans = append(plans, a.Provider)
		}
	}
	if auth == nil {
		for _, w := range windows {
			if _, fresh := remainingShare(w, now); fresh && w.Provider != "" && !slices.Contains(plans, w.Provider) {
				plans = append(plans, w.Provider)
			}
		}
	}
	return plans
}

func (f Frame) UsageRows(plans []string, windows []p.QuotaWindow, provider string, now time.Time) []string {
	return UsageRowsWithAccounts(f, plans, nil, windows, provider, now)
}

func UsageRowsWithAccounts(f Frame, plans []string, accounts map[string]string, windows []p.QuotaWindow, provider string, now time.Time) []string {
	c := f.Copy.Usage
	var rows []string
	for _, plan := range plans {
		if len(rows) > 0 {
			rows = append(rows, "")
		}
		heading := PlanWithAccount(f, planName(plan, f.Copy.Footer.Plan), accounts[plan])
		if plan == provider {
			heading += f.Theme.Accent.Render("   ● " + c.Active)
		} else {
			var rest time.Time
			for _, w := range windows {
				if left, fresh := remainingShare(w, now); w.Provider == plan && fresh && left == 0 && w.ResetsAt != nil && w.ResetsAt.After(rest) {
					rest = *w.ResetsAt
				}
			}
			if !rest.IsZero() {
				heading += f.Theme.Warn.Render("   ○ " + fmt.Sprintf(c.Resting, f.resetTime(rest, now)))
			}
		}
		rows = append(rows, heading)
		for _, slot := range []struct{ id, label string }{{"five_hour", c.FiveHour}, {"seven_day", c.Weekly}} {
			value := f.Theme.Faint.Render(c.Missing)
			for _, w := range windows {
				if w.Provider != plan || w.Window != slot.id {
					continue
				}
				left, fresh := remainingShare(w, now)
				if !fresh {
					continue
				}
				n := int(left) / 10
				fill, label := f.Theme.Accent, f.Theme.Ink
				if left <= 20 {
					fill, label = f.Theme.Warn, f.Theme.Warn.Bold(true)
				}
				value = fill.Render(strings.Repeat("█", n)) + f.Theme.Faint.Render(strings.Repeat("░", 10-n)) +
					"  " + label.Render(fmt.Sprintf(f.Copy.Footer.Remaining, int(left)))
				if w.ResetsAt != nil {
					value += f.Theme.Faint.Render(" · " + fmt.Sprintf(f.Copy.Footer.Reset, f.resetTime(*w.ResetsAt, now)))
				}
				break
			}
			pad := max(ansi.StringWidth(c.FiveHour), ansi.StringWidth(c.Weekly)) - ansi.StringWidth(slot.label)
			rows = append(rows, "  "+f.Theme.Dim.Render(slot.label)+strings.Repeat(" ", max(0, pad))+"  "+value)
		}
	}
	if len(rows) == 0 {
		rows = append(rows, f.Theme.Dim.Render(c.Missing))
	}
	return rows
}
