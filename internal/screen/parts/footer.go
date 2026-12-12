package parts

import (
	"fmt"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

func (f Frame) Footer(path string, redirected bool, turn *p.Turn, now time.Time) string {
	f.Full = true
	t, c := f.Theme, f.Copy
	sep := f.bar(t.Faint).Render(" · ")
	key := func(k, label string) string { return f.bar(t.Dim).Render(k+" ") + f.bar(t.Faint).Render(label) }
	status := f.bar(t.OK).Render("○ ") + f.bar(t.Dim).Render(c.Ready)
	primary, secondary := key("?", c.Help), key("Ctrl+R", c.Recent)
	if turn != nil {
		status = f.bar(t.Accent).Render(RunningMark(f.Spin, t.Motion)+" ") + f.bar(t.Dim).Render(c.Working)
		if sec := int(now.Sub(turn.StartedAt).Seconds()); !turn.StartedAt.IsZero() && sec >= 3 {
			status += sep + f.bar(t.Dim).Render(c.Footer.Elapsed(sec))
		}
		primary, secondary = key("Esc", c.Footer.Stop), key("Ctrl+O", c.Footer.Details)
	}
	status += f.conversationMarks(sep)
	label, reset, more := f.planLabels(now)
	remaining, withReset := label+reset, reset != ""
	if f.AccountWarning != "" {
		status += sep + f.bar(t.Warn).Render(f.AccountWarning)
	}
	if f.Started && turn == nil {
		secondary = key("Ctrl+O", c.Footer.Details)
	}
	var hints []string
	if f.Size == Wide {
		hints = []string{key("/limits", c.Limits), secondary}
	} else if f.Size == Standard && !withReset {
		hints = []string{secondary}
	} else if f.Size == Compact {
		primary = key("?", c.Help)
	}
	hints = append(hints, primary)
	right := strings.Join(hints, sep)
	allHints := []string{key("/limits", c.Limits), secondary, primary}
	allRight := strings.Join(allHints, sep)
	reserved := status + sep + allRight
	if folder := f.folder(path, redirected); f.Size == Wide && folder != "" {
		reserved += sep + folder
	}
	if bars := f.miniPlans(now, sep, f.Width-ansi.StringWidth(reserved)-1); bars != "" {
		remaining, more = bars, nil
		hints, right = allHints, allRight
	}
	remaining = f.joinPlans(remaining, more, now, sep, f.Width-ansi.StringWidth(status+sep+right)-1)
	left := status
	if folder := f.folder(path, redirected); folder != "" && (f.Size == Wide || f.Size == Standard && remaining == "") {
		withFolder := status + sep + f.bar(t.Dim).Render(folder)
		if ansi.StringWidth(withFolder+sep+remaining+right)+1 <= f.Width {
			left = withFolder
		}
	}
	if remaining != "" {
		left += sep + remaining
	}
	for len(hints) > 1 && ansi.StringWidth(left+right)+1 > f.Width {
		hints = hints[1:]
		right = strings.Join(hints, sep)
	}
	return f.split(ansi.Truncate(left, f.Width-ansi.StringWidth(right)-1, "…"), right)
}

func (f Frame) conversationMarks(sep string) string {
	var marks string
	if f.Planning && f.Copy.Footer.Planning != "" {
		marks += sep + f.bar(f.Theme.Info).Render(f.Copy.Footer.Planning)
	}
	if f.NotKept && f.Copy.Footer.NotKept != "" {
		marks += sep + f.bar(f.Theme.Warn).Render(f.Copy.Footer.NotKept)
	}
	return marks
}

func (f Frame) miniPlans(now time.Time, sep string, room int) string {
	if f.Width < 104 || f.AccountWarning != "" {
		return ""
	}
	t := f.Theme
	var plans []string
	for _, r := range f.Readings {
		i, pct := tightestWindow(r.Windows, now)
		if i < 0 {
			if label, _ := f.remaining(r, now); label != "" {
				return ""
			}
			continue
		}
		if displayedShare(pct) <= 20 || r.Age >= staleAfter {
			return ""
		}
		color := t.Accent
		if len(plans) > 0 {
			color = t.Tool
		}
		n := displayedShare(pct) / 20
		plans = append(plans, f.bar(t.Dim).Render(planName(r.Provider, f.Copy.Footer.Plan)+" ")+
			f.bar(color).Render(strings.Repeat("█", n))+f.bar(t.Faint).Render(strings.Repeat("░", 5-n))+
			f.bar(t.Ink).Render(fmt.Sprintf(" %d%%", displayedShare(pct))))
	}
	bars := strings.Join(plans, sep)
	if ansi.StringWidth(bars) > room {
		return ""
	}
	return bars
}

type Reading struct {
	Provider   string
	Windows    []p.QuotaWindow
	Subscribed bool
	Checking   bool
	Age        time.Duration
}

func (f Frame) planLabels(now time.Time) (first, reset string, more []string) {
	for _, r := range f.Readings {
		label, when := f.remaining(r, now)
		if label == "" {
			continue
		}
		if first == "" {
			first, reset = label, when
		} else {
			more = append(more, label+when)
		}
	}
	return
}

func appendPlans(first string, more []string, sep string, room int) string {
	_, joined := countAppendPlans(first, more, sep, room)
	return joined
}

func countAppendPlans(first string, more []string, sep string, room int) (int, string) {
	if first == "" {
		return 0, ""
	}
	shown := 1
	out := first
	for _, plan := range more {
		next := out + sep + plan
		if ansi.StringWidth(next) > room {
			break
		}
		out = next
		shown++
	}
	return shown, out
}

func (f Frame) joinPlans(first string, more []string, now time.Time, sep string, room int) string {
	if len(more) == 0 {
		return first
	}
	want := 1 + len(more)
	bestShown, best := countAppendPlans(first, more, sep, room)
	if bestShown == want {
		return best
	}
	if grouped, count := f.groupedChecking(now); count > bestShown && ansi.StringWidth(grouped) <= room {
		bestShown, best = count, grouped
		if bestShown == want {
			return best
		}
	}
	for _, mode := range []compactPlanMode{compactUnknown, compactPercent, compactMinimal} {
		items := f.compactPlanLabels(now, mode)
		if len(items) == 0 {
			continue
		}
		shown, joined := countAppendPlans(items[0], items[1:], sep, room)
		if shown > bestShown && ansi.StringWidth(joined) <= room {
			bestShown, best = shown, joined
			if bestShown == want {
				return best
			}
		}
	}
	return best
}

type compactPlanMode uint8

const (
	compactUnknown compactPlanMode = iota
	compactPercent
	compactMinimal
)

func (f Frame) groupedChecking(now time.Time) (string, int) {
	var names []string
	for _, r := range f.Readings {
		if i, _ := tightestWindow(r.Windows, now); i >= 0 {
			return "", 0
		}
		name := planName(r.Provider, "")
		if !r.Subscribed && name == "" && !r.Checking {
			continue
		}
		if !r.Subscribed || name == "" || !r.Checking {
			return "", 0
		}
		names = append(names, name)
	}
	if len(names) < 2 {
		return "", 0
	}
	return f.bar(f.Theme.Faint).Render(strings.Join(names, " · ") + " " + f.Copy.Footer.Checking), len(names)
}

func (f Frame) compactPlanLabels(now time.Time, mode compactPlanMode) []string {
	var items []string
	for _, r := range f.Readings {
		if s := f.remainingCompact(r, now, mode); s != "" {
			items = append(items, s)
		}
	}
	return items
}

func (f Frame) remainingCompact(r Reading, now time.Time, mode compactPlanMode) string {
	i, percent := tightestWindow(r.Windows, now)
	if i < 0 {
		c, name := f.Copy.Footer, planName(r.Provider, "")
		switch {
		case !r.Subscribed || name == "" && !r.Checking:
			return ""
		case name == "":
			name = c.CheckingPlan
		case r.Checking:
			if mode == compactMinimal {
				name += " …"
			} else {
				name += " " + c.Checking
			}
		default:
			name += " " + c.UnknownShort
		}
		return f.bar(f.Theme.Faint).Render(name)
	}
	if mode == compactUnknown {
		label, reset := f.remaining(r, now)
		return label + reset
	}
	tight := &r.Windows[i]
	warn := percent <= 20
	style := f.bar(f.Theme.Faint)
	name := fit(planName(r.Provider, f.Copy.Footer.Plan), min(24, f.Width/4))
	label := fmt.Sprintf("%s %d%%", name, displayedShare(percent))
	reset := ""
	if warn {
		style = f.bar(f.Theme.Warn).Bold(true)
		label = "! " + label
		if mode == compactPercent && tight.ResetsAt != nil {
			when := f.resetTime(*tight.ResetsAt, now)
			reset = f.bar(f.Theme.Warn).Render(" (" + when + ")")
		}
	}
	out := style.Render(label) + reset
	if age := r.Age; age >= staleAfter {
		ago := fmt.Sprintf(f.Copy.Footer.Ago, int(age.Minutes()))
		if age >= time.Hour {
			ago = fmt.Sprintf(f.Copy.Footer.AgoHours, int(age.Hours()))
		}
		out += f.bar(f.Theme.Faint).Render(" (" + ago + ")")
	}
	return out
}

const staleAfter = 10 * time.Minute

func (f Frame) remaining(r Reading, now time.Time) (string, string) {
	i, percent := tightestWindow(r.Windows, now)
	if i < 0 {
		c, name := f.Copy.Footer, planName(r.Provider, "")
		switch {
		case !r.Subscribed || name == "" && !r.Checking:
			return "", ""
		case name == "":
			name = c.CheckingPlan
		case r.Checking:
			name += " " + c.Checking
		case f.Size == Compact:
			name += " " + c.UnknownShort
		default:
			name += " " + c.Unknown
		}
		return f.bar(f.Theme.Faint).Render(name), ""
	}
	tight := &r.Windows[i]
	warn := percent <= 20
	style := f.bar(f.Theme.Faint)
	name := fit(planName(r.Provider, f.Copy.Footer.Plan), min(24, f.Width/4))
	label := name + " " + fmt.Sprintf(f.Copy.Footer.Remaining, displayedShare(percent))
	reset := ""
	if warn {
		style = f.bar(f.Theme.Warn).Bold(true)
		label = "! " + label
		if tight.ResetsAt != nil {
			when := f.resetTime(*tight.ResetsAt, now)
			reset = f.bar(f.Theme.Warn).Render(" · " + fmt.Sprintf(f.Copy.Footer.Reset, when))
			if f.Size == Compact {
				reset = f.bar(f.Theme.Warn).Render(" (" + when + ")")
			}
		}
	}
	label = style.Render(label)
	if age := r.Age; age >= staleAfter {
		ago := fmt.Sprintf(f.Copy.Footer.Ago, int(age.Minutes()))
		if age >= time.Hour {
			ago = fmt.Sprintf(f.Copy.Footer.AgoHours, int(age.Hours()))
		}
		label += f.bar(f.Theme.Faint).Render(" (" + ago + ")")
	}
	return label, reset
}
