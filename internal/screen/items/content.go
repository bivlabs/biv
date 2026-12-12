package items

import (
	"fmt"
	"path"
	"strings"

	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/text"
)

func (r *rowWriter) message(i p.Item) {
	t := r.theme
	if i.Role == p.RoleUser {
		r.rows = append(r.rows, "")
		for _, s := range wrap(i.Text, r.block-2) {
			r.line("▌ ", t.Accent.Bold(true).Inherit(t.Sel), s+strings.Repeat(" ", max(0, r.block-2-cells(s))), t.Ink.Bold(true).Inherit(t.Sel))
		}
		r.rows = append(r.rows, "")
		return
	}
	r.rows = append(r.rows, "")
	for _, row := range text.Markdown(i.Text, r.width) {
		var b strings.Builder
		b.WriteString("  ")
		for _, span := range row.Segs {
			b.WriteString(t.Style(span.Class).Render(span.Text))
		}
		r.rows = append(r.rows, b.String())
	}
	switch i.State {
	case p.ItemRunning:
		n := len(r.rows) - 1
		if r.rows[n] == "" || cells(r.rows[n]) >= r.width+2 {
			r.rows = append(r.rows, "  ")
			n++
		}
		r.rows[n] += t.Accent.Render("▍")
	case p.ItemCompleted:
		if i.Text == "" {
			r.line("", t.Ink, title(i, r.width), t.Ink)
		}
	}
}

func (r *rowWriter) plan(i p.Item, wide bool) {
	t, l := r.theme, r.labels
	prefix := "│ "
	defer func() { r.rows = append(r.rows, "") }()
	head := func(s string) { r.line(prefix, t.Info, label(s, r.width-cells(prefix)), t.Ink.Bold(true)) }
	var plan p.PlanDetail
	if i.Detail != nil && i.Detail.Plan != nil {
		plan = *i.Detail.Plan
	}
	understood := plan.Goal != "" && l.Understood != ""
	if understood {
		var body []string
		pad := max(cells(l.Goal), cells(l.For), cells(l.DoneWhen)) + 2
		field := func(name, bullet, text string) {
			lead := name + strings.Repeat(" ", pad-cells(name)) + bullet
			for _, row := range wrap(text, min(r.block-4, r.width-4)-cells(lead)) {
				body = append(body, t.Dim.Inherit(t.Band).Render(lead)+t.Ink.Inherit(t.Band).Render(row))
				lead = strings.Repeat(" ", cells(lead))
			}
		}
		field(l.Goal, "", plan.Goal)
		if wide {
			field(l.For, "", plan.ForWhom)
		}
		name := l.DoneWhen
		for _, s := range plan.DoneWhen {
			field(name, "· ", s)
			name = ""
		}
		r.rows = append(r.rows, parts.Box(r.block, l.Understood, t.Info, t.Band, body)...)
	}
	if !understood || plan.Page != "" || len(plan.Steps) > 0 {
		if understood {
			r.rows = append(r.rows, "")
		}
		if l.Steps != "" {
			head(l.Steps)
		} else {
			head(title(i, r.width-cells(prefix)))
		}
		r.paragraph(prefix, t.Info, plan.Page, t.Ink)
		prefix := prefix + "  "
		for index, step := range plan.Steps {
			symbol, style := "○", t.Faint
			switch step.Status {
			case "doing":
				symbol, style = "●", t.Accent
			case "done":
				symbol, style = "✓", t.OK
			case "dropped":
				symbol = "×"
			}
			lead := fmt.Sprintf("%s %d. ", symbol, index+1)
			for _, row := range wrap(step.Title, r.width-cells(prefix+lead)) {
				r.rows = append(r.rows, "  "+t.Info.Render(prefix)+style.Render(lead)+t.Ink.Render(row))
				lead = strings.Repeat(" ", cells(lead))
			}
		}
	}
	r.paragraph(prefix, t.Info, i.Display.Summary, t.Dim)
}

func (r *rowWriter) evidence(i p.Item, wide bool, words parts.EvidenceLabels) {
	t := r.theme
	var lines []p.EvidenceLine
	if i.Detail != nil && i.Detail.Evidence != nil {
		lines = i.Detail.Evidence.Lines
	}
	header := "checked"
	for _, line := range lines {
		if line.Mark == "failed" {
			header = "failed"
			break
		}
		if line.Mark != "checked" {
			header = "unchecked"
		}
	}
	mark := func(value string) (string, string, lipgloss.Style) {
		switch value {
		case "checked":
			return "✓ ", words.Checked, t.OK
		case "failed":
			return "✗ ", words.Failed, t.Bad
		default:
			return "○ ", words.NotChecked, t.Warn
		}
	}
	if Card(i) && words.Done != "" {
		r.resultCard(*i.Detail.Evidence, header, mark, words, wide)
		return
	}
	prefix, _, style := mark(header)
	r.line(prefix, style, activityLabel(i, r.width-2), t.Ink)
	for _, line := range lines {
		prefix, word, style := mark(line.Mark)
		body := t.Ink
		if line.Mark == "unchecked" {
			body = t.Dim
		}
		prefix = "  " + prefix
		if wide {
			prefix += word + "  "
			r.line(prefix, style, label(line.Text, r.block-cells(prefix)), body)
			continue
		}
		rows := wrap(line.Text, r.block-cells(prefix))
		if len(rows) == 0 {
			rows = []string{""}
		}
		for _, row := range rows {
			r.line(prefix, style, row, body)
			prefix = "    "
		}
	}
}

func Card(i p.Item) bool {
	return i.Kind == p.ItemEvidence && i.Detail != nil && i.Detail.Evidence != nil && len(i.Detail.Evidence.Files) > 0
}

func (r *rowWriter) resultCard(e p.EvidenceDetail, worst string, mark func(string) (string, string, lipgloss.Style), words parts.EvidenceLabels, wide bool) {
	t := r.theme
	title, accent := words.Done, t.OK
	switch worst {
	case "failed":
		title, accent = words.Trouble, t.Warn
	case "unchecked":
		title, accent = words.Made, t.Accent
	}
	made := path.Base(e.Files[0])
	if e.Bytes != nil {
		size := " · " + p.FileSize(*e.Bytes)
		made = label(made, 32-cells(size)) + size
	}
	var body []string
	for _, line := range e.Lines {
		prefix, _, style := mark(line.Mark)
		for _, row := range wrap(line.Text, r.block-8) {
			body = append(body, style.Render(prefix)+t.Ink.Render(row))
			prefix = "  "
		}
	}
	for _, usage := range e.Usage {
		line, caveat := words.PlanUsage(usage, wide)
		if line != "" {
			body = append(body, "", t.Faint.Render("· ")+t.Dim.Render(line))
			if caveat != "" {
				body = append(body, t.Faint.Render("  "+caveat))
			}
		}
	}
	card, _ := parts.Frame{Layout: parts.Layout{Block: r.block}, Theme: t}.Card(title, label(made, 32), words.Details, body, 0, len(body)+4, accent)
	r.rows = append(r.rows, "")
	r.rows = append(r.rows, card...)
}
