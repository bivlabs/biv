package items

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

type Renderer struct {
	Evidence parts.EvidenceLabels
	Plan     parts.PlanLabels
	Quiet    parts.QuietLineLabels
	Route    parts.RouteReportLabels
	Copy     parts.Copy
	Language string
	Now      time.Time
	Spin     int
	Open     bool
}

func Transient(i p.Item) bool {
	return i.Kind == p.ItemThinking || i.Kind == p.ItemNotice && i.Detail != nil && i.Detail.Tool != "" && i.Open == nil
}

func Hidden(i p.Item) bool {
	return (Transient(i) || i.Superseded) && i.State != p.ItemRunning || i.Detail != nil && i.Detail.PlanPage != nil
}

func itemNotice(i p.Item, kind string) *p.NoticeDetail {
	if i.Kind != p.ItemNotice || i.Detail == nil || i.Detail.Notice == nil || i.Detail.Notice.Kind != kind {
		return nil
	}
	return i.Detail.Notice
}

func (screen Renderer) Render(i p.Item, l parts.Layout, t theme.Theme) string {
	if l.Prose < 4 {
		return ""
	}
	r := rowWriter{theme: t, width: min(88, l.Prose), block: l.Block, labels: screen.Plan, spin: screen.Spin}
	i.Display = parts.BoundDisplay(i.Display, r.width-2)
	words := screen.Evidence
	if screen.Open && i.Open != nil {
		words.Details = t.Pill(words.Open, true) + t.Dim.Inherit(t.Band).Render("  "+words.Details)
	}
	if i.Kind == p.ItemQuestion && i.State == p.ItemCompleted && i.Detail != nil && i.Detail.Answer != nil {
		a := i.Detail.Answer
		var picked []string
		for _, choice := range a.Labels {
			name, _ := parts.ChoiceLabel(choice)
			picked = append(picked, name)
		}
		if a.Text != "" {
			picked = append(picked, a.Text)
		}
		mark, ink, answer := t.Accent.Render("✓ "), t.Ink, strings.Join(picked, ", ")
		if a.LeftToBiv {
			mark, ink, answer = t.Faint.Render("· "), t.Dim, parts.QuestionWords(screen.Language).Left
		}
		line := mark + t.Dim.Render(title(i, r.width-2)+" → ") + ink.Render(label(answer, r.width))
		return "  " + ansi.Truncate(line, r.width, "…")
	}
	if i.Superseded {
		if i.State == p.ItemRunning {
			r.line("· ", t.Info, label(i.Display.Doing, r.width-2), t.Dim)
		}
		return strings.Join(r.rows, "\n")
	}
	if i.Detail != nil && i.Detail.PlanPage != nil {
		return ""
	}
	if i.Detail != nil && i.Detail.Route != nil {
		f := parts.Frame{Layout: l, Theme: t}
		f.Copy.RouteReport = screen.Route
		if rows := parts.RouteReportNote(f, RouteReportInput(*i.Detail.Route, screen.Now, screen.Language)); rows != nil {
			return strings.Join(rows, "\n")
		}
	}
	if row, ok := trialRow(i, parts.Frame{Layout: l, Theme: t, Copy: screen.Copy, Spin: screen.Spin}); ok {
		return row
	}
	if removal, ok := ConversationRemoval(i); ok {
		return parts.ConversationRemoveLine(parts.Frame{Layout: l, Theme: t, Copy: screen.Copy}, removal)
	}
	if n := itemNotice(i, "route_switch"); n != nil && n.Provider != "" {
		f := parts.Frame{Layout: l, Theme: t}
		f.Copy.Quiet = screen.Quiet
		return parts.RouteNoticeLine(f, parts.RouteNotice{Provider: n.Provider, Reason: n.Reason})
	}
	if d := i.Detail; i.Kind == p.ItemNotice && d != nil && d.MemoryUsed != nil {
		return parts.Frame{Layout: l, Theme: t, Copy: screen.Copy}.MemoryUsedLine(d.MemoryUsed.Count)
	}
	if Transient(i) {
		if i.State == p.ItemRunning {
			r.live(i)
		}
		return strings.Join(r.rows, "\n")
	}
	if i.Kind == p.ItemTool && i.State == p.ItemFailed && i.Display.Done != "" && i.Display.Next == "" {
		r.line("· ", t.Info, label(i.Display.Done, min(60, r.width-2)), t.Dim)
		return strings.Join(r.rows, "\n")
	}
	if i.State == p.ItemFailed || i.State == p.ItemResultUnknown {
		failure := FailureLine(i.Display, i.State == p.ItemResultUnknown, screen.Language, r.width, t)
		if i.Kind == p.ItemEvidence {
			r.evidence(i, l.Size == parts.Wide, words)
			r.rows = append(r.rows, "", failure)
			return strings.Join(r.rows, "\n")
		}
		return "\n" + failure
	}
	switch i.Kind {
	case p.ItemMessage:
		r.message(i)
	case p.ItemPlan:
		r.plan(i, l.Size == parts.Wide)
	case p.ItemEvidence:
		r.evidence(i, l.Size == parts.Wide, words)
	case p.ItemError:
		mark, style := stateMark(i.State, "", t.Bad, t, r.spin)
		if mark != "" {
			mark += " "
		}
		r.line("▌ ", t.Bad.Bold(true), mark+title(i, r.width-2-cells(mark)), style.Bold(true))
		r.paragraph("▌ ", t.Bad, i.Display.Summary, t.Ink)
		r.paragraph("▌ ", t.Bad, i.Display.Next, t.Dim)
	default:
		r.activity(i)
	}
	return strings.Join(r.rows, "\n")
}

type rowWriter struct {
	theme        theme.Theme
	width, block int
	labels       parts.PlanLabels
	spin         int
	rows         []string
}

func (r *rowWriter) live(i p.Item) {
	t, w := r.theme, r.width-2
	mark, style := stateMark(p.ItemRunning, "", t.Tool, t, r.spin)
	s := activityLabel(i, w)
	if i.Kind == p.ItemThinking {
		style = t.Faint
	} else if i.Display.Summary != "" {
		s = label(s+" · "+i.Display.Summary, w)
	}
	r.line(mark+" ", style, s, t.Ink)
	if i.Kind != p.ItemNotice || i.Text == "" {
		return
	}
	rows := strings.Split(i.Text, "\n")
	for j, row := range rows {
		row = "    " + t.Faint.Render("│ "+ansi.Truncate(clean(row), w-6, "…"))
		if j == len(rows)-1 && t.Motion {
			row += t.Accent.Render("▍")
		}
		r.rows = append(r.rows, row)
	}
}

func (r *rowWriter) line(prefix string, mark lipgloss.Style, s string, style lipgloss.Style) {
	r.rows = append(r.rows, "  "+mark.Render(prefix)+style.Render(s))
}

func (r *rowWriter) paragraph(prefix string, mark lipgloss.Style, s string, style lipgloss.Style) {
	for _, row := range wrap(s, r.width-cells(prefix)) {
		r.line(prefix, mark, row, style)
	}
}

func stateMark(s p.ItemState, done string, style lipgloss.Style, t theme.Theme, spin int) (string, lipgloss.Style) {
	switch s {
	case p.ItemRunning:
		return parts.RunningMark(spin, t.Motion), style
	case p.ItemFailed:
		return "✗", t.Bad
	case p.ItemResultUnknown:
		return "?", t.Warn
	default:
		return done, style
	}
}

func title(i p.Item, width int) string {
	return label(i.Display.Title, min(48, width))
}

func activityLabel(i p.Item, width int) string {
	switch i.State {
	case p.ItemRunning:
		if i.Display.Doing != "" {
			return label(i.Display.Doing, min(60, width))
		}
	case p.ItemCompleted:
		if i.Display.Done != "" {
			return label(i.Display.Done, min(60, width))
		}
	}
	return title(i, width)
}

func (r *rowWriter) activity(i p.Item) {
	t, w := r.theme, r.width-2
	mark, style, body := "·", t.Faint, t.Ink
	s := title(i, w)
	explain := true
	switch i.Kind {
	case p.ItemThinking, p.ItemTool:
		s, body = activityLabel(i, w), t.Dim
		explain = false
		if i.Kind == p.ItemTool {
			mark, style = "▸", t.Tool
			if i.State == p.ItemCompleted {
				mark, style = "✓", t.OK
			}
		}
	case p.ItemNotice:
		if notice, ok := plainNotice(i, r.width); ok {
			r.line("", t.Info, notice, t.Dim)
			return
		}
		style, body = t.Info, t.Dim
		if n := i.Detail; n != nil && n.Notice != nil && n.Notice.Kind == "sources" && i.Text != "" {
			first, _, _ := strings.Cut(i.Text, "\n")
			line := label(first, w)
			if head, target, found := strings.Cut(line, ": "); found {
				r.rows = append(r.rows, "  "+t.Tool.Render("▸ ")+t.Dim.Render(head+": ")+t.Info.Render(target))
			} else {
				r.line("▸ ", t.Tool, line, t.Dim)
			}
			return
		}
		if i.State == p.ItemCompleted && i.Display.Done != "" {
			s = label(i.Display.Done, w)
		}
		if i.Open != nil {
			mark, style = "✓", t.OK
		}
	case p.ItemApproval, p.ItemQuestion:
		if i.State == p.ItemCompleted && i.Display.Done != "" {
			s = label(s+" → "+label(i.Display.Done, 60), w)
		}
	}
	mark, style = stateMark(i.State, mark, style, t, r.spin)
	if i.State == p.ItemRunning {
		body = t.Ink
		switch i.Kind {
		case p.ItemApproval:
			mark, style = "!", t.Warn
		case p.ItemQuestion:
			mark, style = "?", t.Accent
		}
	}
	if d := i.Detail; i.State == p.ItemCompleted && d != nil && (d.Tool == "write_file" || d.Tool == "edit_file") {
		head, tail, found := strings.Cut(s, " · ")
		line := "  " + style.Render(mark+" ") + t.Ink.Render(head)
		if found {
			line += t.Dim.Render(" · " + tail)
		}
		r.rows = append(r.rows, line)
	} else {
		r.line(mark+" ", style, s, body)
	}
	if (i.Kind == p.ItemQuestion || i.Kind == p.ItemApproval) && i.State == p.ItemRunning {
		r.paragraph("  ", style, i.Display.Doing, t.Ink)
	}
	if explain {
		r.paragraph("  ", style, i.Display.Summary, t.Dim)
		r.paragraph("  ", style, i.Display.Next, t.Dim)
	}
}

func plainNotice(i p.Item, width int) (string, bool) {
	if i.Detail == nil {
		return "", false
	}
	d := i.Display
	if i.Detail.Route != nil {
		return label(strings.Join(strings.Fields(d.Summary+" "+d.Next), " "), width), true
	}
	if n := i.Detail.Notice; n != nil && n.Kind == "route_switch" {
		for _, s := range []string{d.Done, d.Summary, d.Title} {
			if s != "" {
				return label(s, width), true
			}
		}
	}
	if c := i.Detail.Computer; c != nil && (strings.HasPrefix(c.Event, "handoff_") || c.Event == "result_opened") {
		line := strings.TrimSpace(strings.Join([]string{d.Title, d.Summary, d.Next}, " "))
		if d.Next != "" && cells(line) > width {
			line = d.Next
		}
		return label(line, width), true
	}
	return "", false
}
