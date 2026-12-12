package items

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/text"
)

func Detail(i p.Item, f parts.Frame) []string {
	return MemberDetail(i, f, p.ItemTime{}, false)
}

func CheckStep(i p.Item, f parts.Frame) []string {
	return MemberDetail(i, f, p.ItemTime{}, true)
}

func MemberDetail(i p.Item, f parts.Frame, at p.ItemTime, nextCheck bool) []string {
	c, t := f.Copy.Detail, f.Theme
	r := rowWriter{width: min(f.Prose, f.Block), theme: t}
	i.Display = parts.BoundDisplay(i.Display, r.width-2)
	mark, heading, log := t.Tool, t.Ink.Bold(true), t.Ink
	if d := i.Detail; d != nil && d.Check != nil {
		log = t.Faint
		if nextCheck {
			heading = t.Dim
		}
		if i.State == p.ItemCompleted {
			mark = t.OK
			if d.Check.Errors != nil && *d.Check.Errors > 0 || d.Check.Missed {
				mark = t.Warn
			}
		}
	}
	title := cmp.Or(i.Display.Done, i.Display.Title, i.Display.Doing)
	if clock := parts.StepClock(f.Copy, at.At, time.Duration(at.DurationMS)*time.Millisecond); clock != "" {
		title = clock + "  " + title
	}
	r.paragraph("▸ ", mark, title, heading)
	r.rows = append(r.rows, "")
	field := func(label string, values ...string) {
		for _, s := range values {
			if s != "" {
				if label != "" {
					r.paragraph("", t.Faint, label, t.Dim.Bold(true))
					label = ""
				}
				r.paragraph("  ", t.Faint, s, log)
			}
		}
	}
	d := i.Detail
	if d == nil || (d.Plan == nil && d.Evidence == nil) || i.TextRef != "" {
		field("", i.Text)
	}
	if d == nil {
		field("", i.Display.Summary, i.Display.Next)
		return r.rows
	}
	field(c.Tool, d.Tool)
	field(c.Path, d.Paths...)
	if d.Command != "" {
		r.code(c.Input, "sh", d.Command)
	}
	if d.Edit != nil && d.Tool != "rename_symbol" {
		change, ok := text.Compare(d.Edit.Old, d.Edit.New)
		if !ok || change.TooLong {
			field(c.Before, d.Edit.Old)
			field(c.After, d.Edit.New)
		} else {
			label := c.Input
			if i.State == p.ItemCompleted {
				label = c.Change
			}
			r.paragraph("", t.Dim, label, t.Dim.Bold(true))
			r.classed(change.Rows(r.width)[1:])
		}
	}
	if d.ExitCode != nil {
		field(c.Exit, strconv.Itoa(*d.ExitCode))
	}
	if d.Output != "" {
		lang := ""
		if d.Tool == "read_file" && len(d.Paths) > 0 {
			lang = strings.TrimPrefix(filepath.Ext(d.Paths[0]), ".")
		}
		if lang == "" && json.Valid([]byte(d.Output)) {
			lang = "json"
		}
		if lang != "" {
			if d.Check != nil {
				r.paragraph("", t.Faint, c.Output, t.Dim.Bold(true))
				for _, line := range text.Highlight(clean(lang), strings.Split(clean(d.Output), "\n"), true, r.width) {
					var b strings.Builder
					for _, seg := range line.Segs {
						b.WriteString(seg.Text)
					}
					r.line("", t.Faint, b.String(), t.Faint)
				}
			} else {
				r.code(c.Output, clean(lang), d.Output)
			}
		} else {
			field(c.Output, d.Output)
		}
	}
	attachments := len(d.Blobs)
	if plan := d.Plan; plan != nil {
		field("", plan.Page)
		for j, step := range plan.Steps {
			mark := map[string]string{"done": "✓", "doing": "●", "dropped": "×"}[step.Status]
			field("", fmt.Sprintf("%s %d. %s", cmp.Or(mark, "○"), j+1, step.Title))
		}
	}
	if e := d.Evidence; e != nil {
		for _, l := range e.Lines {
			mark := map[string]string{"checked": "✓", "failed": "✗"}[l.Mark]
			field("", cmp.Or(mark, "○")+" "+l.Text)
		}
		for _, check := range e.Commands {
			result := map[string]string{"passed": "✓ " + c.Passed, "failed": "✗ " + c.Failed}[check.Result]
			label := cmp.Or(result, "○ "+c.Unknown)
			if check.ExitCode != nil && *check.ExitCode != 0 {
				label += fmt.Sprintf(" (%s %d)", c.Exit, *check.ExitCode)
			}
			field(label, check.Command)
		}
		var gaps []string
		for _, g := range e.Gaps {
			gaps = append(gaps, cmp.Or(g.Detail, g.Code))
		}
		field(c.Gaps, gaps...)
		field(c.Sources, e.Sources...)
		field(c.Files, e.Files...)
		attachments += len(e.Screenshots)
	}
	if attachments > 0 {
		field(c.Attachments, strconv.Itoa(attachments))
	}
	if n := d.Notice; n != nil {
		field(c.Gaps, n.LeftOut...)
		field("", n.Choices...)
	}
	if a := d.Computer; a != nil {
		field(c.Steps, a.Event, a.Subject, a.Outcome)
	}
	if x := d.Extension; x != nil {
		field(c.Steps, x.Event, x.Name, x.Host, x.Tool, x.Hook, x.Outcome)
	}
	field("", i.Display.Summary, i.Display.Next)
	return r.rows
}

func (r *rowWriter) code(label, lang, source string) {
	r.paragraph("", r.theme.Faint, label, r.theme.Dim.Bold(true))
	r.classed(text.Highlight(lang, strings.Split(clean(source), "\n"), true, r.width))
}

func (r *rowWriter) classed(lines []text.Line) {
	for _, line := range lines {
		var b strings.Builder
		b.WriteString("  ")
		for _, s := range line.Segs {
			b.WriteString(r.theme.Style(s.Class).Render(s.Text))
		}
		r.rows = append(r.rows, b.String())
	}
}
