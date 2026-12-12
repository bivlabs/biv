package parts

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

type LastTimeState struct {
	Did  string
	Next string
	At   time.Time
	Now  time.Time
}

func LastTimeNote(f Frame, s LastTimeState) []string {
	did := oneLine(s.Did)
	next := oneLine(s.Next)
	if did == "" && next == "" {
		return nil
	}
	h, t := f.Copy.Handoff, f.Theme
	when := formatRelativeTime(s.At, s.Now, f.Copy.Time)

	head := h.LastTime
	if when != "" {
		head += " (" + when + ")"
	}
	if f.Size == Tiny {
		return lastTimeTiny(f, head, did, next)
	}

	w := min(f.Prose, max(12, f.Width-2))
	inner := max(8, w-4)

	var rows []string
	if did != "" {
		didLines := wrapMaxTwo(head+": "+did, inner)
		for i, line := range didLines {
			if i == 0 {
				rows = append(rows, "  "+t.Info.Render("· ")+t.Dim.Render(line))
			} else {
				rows = append(rows, "    "+t.Dim.Render(line))
			}
		}
	}
	if next != "" {
		prefix := h.NextWas + ": "
		if did == "" {
			prefix = head + " · " + prefix
		}
		nextLines := wrapMaxTwo(prefix+next, inner)
		for i, line := range nextLines {
			if i == 0 && did == "" {
				rows = append(rows, "  "+t.Info.Render("· ")+t.Dim.Render(line))
			} else {
				rows = append(rows, "    "+t.Faint.Render(line))
			}
		}
	}
	return rows
}

func lastTimeTiny(f Frame, head, did, next string) []string {
	h, t := f.Copy.Handoff, f.Theme
	var rows []string
	if did != "" {
		rows = append(rows, t.Info.Render("· ")+t.Dim.Render(fit(head+": "+did, max(1, f.Width-2))))
	}
	if next != "" {
		prefix := h.NextWas + ": "
		if did == "" {
			rows = append(rows, t.Info.Render("· ")+t.Dim.Render(fit(head+" · "+prefix+next, max(1, f.Width-2))))
		} else {
			rows = append(rows, "  "+t.Faint.Render(fit(prefix+next, max(1, f.Width-2))))
		}
	}
	return rows
}

func wrapMaxTwo(text string, width int) []string {
	lines := strings.Split(ansi.Wrap(text, max(1, width), ""), "\n")
	if len(lines) > 2 {
		lines = lines[:2]
		trimmed := strings.TrimRight(lines[1], " ,.;:")
		if ansi.StringWidth(trimmed)+1 <= width {
			lines[1] = trimmed + "…"
		} else {
			lines[1] = ansi.Truncate(trimmed, max(1, width-1), "") + "…"
		}
	}
	return lines
}
