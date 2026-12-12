package parts

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var stageOrder = [...]string{"understand", "research", "plan", "build", "check", "result"}

func (f Frame) StageStrip(stage string, skipped []string, elapsed string) string {
	t, names := f.Theme, f.Copy.Stages
	at := max(0, slices.Index(stageOrder[:], stage))
	sep := t.Faint.Render(" › ")
	cell := func(i int, suffix string) string {
		switch {
		case i < at && slices.Contains(skipped, stageOrder[i]):
			return t.Faint.Render("· " + names[i])
		case i < at:
			return t.OK.Render("✓ " + names[i])
		case i == at:
			return t.Pill(RunningMark(f.Spin, t.Motion)+" "+names[i]+suffix, true)
		default:
			return t.Faint.Render("○ " + names[i])
		}
	}
	right := t.Dim.Render(elapsed)
	room := f.Width - 2 - ansi.StringWidth(right) - 2
	var cells []string
	for i := range names {
		cells = append(cells, cell(i, ""))
	}
	row := strings.Join(cells, sep)
	if ansi.StringWidth(row) > room {
		cells = cells[:0]
		if at > 0 {
			cells = append(cells, t.OK.Render("✓ ")+t.Dim.Render("…"))
		}
		cells = append(cells, cell(at, fmt.Sprintf(" (%d/%d)", at+1, len(names))))
		for i := at + 1; i < len(names); i++ {
			if next := append(slices.Clone(cells), cell(i, "")); ansi.StringWidth(strings.Join(next, sep)) <= room {
				cells = next
			}
		}
		row = strings.Join(cells, sep)
	}
	return f.spread("  "+row, right)
}
