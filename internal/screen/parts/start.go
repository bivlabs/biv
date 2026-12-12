package parts

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func center(line string, width int) string {
	return strings.Repeat(" ", max(0, (width-ansi.StringWidth(line))/2)) + strings.TrimRight(line, " ")
}

func (f Frame) Empty(path string, redirected bool, notes []string, room, selected int, now time.Time) ([]string, bool) {
	t, c := f.Theme, f.Copy.Start
	marked := f.Width >= 60 && f.Height >= 18
	cards := f.Folder.Known && !f.Folder.Empty()
	var rows []string
	if marked {
		rows = append(rows, "")
		if !cards && f.Height > 24 {
			rows = append(rows, "")
		}
		for _, row := range f.mark() {
			rows = append(rows, center(row, f.Width))
		}
		rows = append(rows, "")
	}
	name := f.startFolder(path, redirected)
	if cards {
		summary := t.Dim.Render(c.summary(f.Folder))
		lead := ""
		if f.Size == Wide {
			lead = t.Ink.Bold(true).Render(strings.TrimSuffix(c.Headline, ".")) + t.Faint.Render("   ·   ")
		}
		name = suffix(name, max(1, f.Width-ansi.StringWidth(lead+summary)-6))
		rows = append(rows, center(lead+t.Pill(name, false)+"  "+summary, f.Width), "")
		budget := room - 1
		if marked {
			budget -= len(markGlyphs)
		}
		rows = append(rows, f.starterDeck(selected, budget)...)
	} else {
		rule := t.Border.Render("──────────────")
		rows = append(rows, center(rule+"  "+t.Accent.Render("◆")+"  "+rule, f.Width), "", center(t.Ink.Bold(true).Render(c.Headline), f.Width), center(t.Dim.Render(c.Tagline), f.Width), "")
		if f.Folder.Empty() {
			name = suffix(name, f.Width-1-ansi.StringWidth(c.EmptyFolder))
		}
		badge := t.Dim.Render(name)
		if f.Folder.Empty() {
			badge += " " + t.Faint.Render(c.EmptyFolder)
		}
		var line string
		for _, p := range f.startPills(now) {
			if line != "" && ansi.StringWidth(line+" "+p) > f.Width {
				rows = append(rows, center(line, f.Width))
				line = ""
			}
			if line != "" {
				line += " "
			}
			line += p
		}
		if line != "" && badge != "" {
			if ansi.StringWidth(line+badge)+5 > f.Width {
				rows = append(rows, center(line, f.Width))
				line = ""
			} else {
				line += t.Faint.Render("  ·  ")
			}
		}
		if line+badge != "" {
			rows = append(rows, center(line+badge, f.Width))
		}
	}
	var footnotes []string
	if marked {
		if redirected {
			footnotes = append(footnotes, "  "+t.Info.Render("· ")+t.Dim.Render(f.Copy.Safe), "    "+t.Dim.Render(f.Copy.SafeNext))
		}
		for _, note := range notes {
			footnotes = append(footnotes, "  "+note)
		}
	}
	if !f.Full {
		room--
	}
	for i := len(rows) - 1; i >= 0 && len(rows)+len(footnotes) > room; i-- {
		if rows[i] == "" {
			rows = slices.Delete(rows, i, i+1)
		}
	}
	if len(footnotes) > 0 && f.Full && marked && len(rows)+len(footnotes) < room {
		rows = append(rows, make([]string, room-len(rows)-len(footnotes))...)
	}
	return append(rows, footnotes...), marked
}

func (f Frame) startFolder(path string, redirected bool) string {
	if redirected {
		return "~/Biv"
	}
	if path == "" {
		return ""
	}
	name, inHome := shortenHomePath(path)
	if !inHome || name == "~" {
		name = filepath.Base(path)
	}
	return suffix(oneLine(name), f.Width-4)
}

func (f Frame) startPills(now time.Time) []string {
	var pills []string
	for _, r := range f.Readings {
		name := oneLine(planName(r.Provider, r.Provider))
		if !r.Subscribed || name == "" {
			continue
		}
		left := 101.0
		for _, window := range r.Windows {
			if share, ok := remainingShare(window, now); ok {
				left = min(left, share)
			}
		}
		if left <= 100 {
			name += fmt.Sprintf(" %d%%", int(left))
		}
		pills = append(pills, f.Theme.Pill("● "+fit(name, f.Width-4), len(pills) == 0))
	}
	return pills
}
