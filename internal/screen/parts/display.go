package parts

import (
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

func BoundDisplay(d p.Display, width int) p.Display {
	line := func(s string, cap int) string {
		return fit(strings.Join(strings.Fields(oneLine(s)), " "), min(width, cap))
	}
	d.Title = line(d.Title, 48)
	d.Doing = line(d.Doing, 60)
	d.Done = line(d.Done, 60)
	d.Next = line(d.Next, width)
	w := max(1, min(88, width))
	var rows []string
	for paragraph := range strings.SplitSeq(ansi.Strip(d.Summary), "\n") {
		rows = append(rows, strings.Split(ansi.Wrap(oneLine(paragraph), w, ""), "\n")...)
		if len(rows) > 3 {
			rows = rows[:3]
			rows[2] = ansi.Truncate(rows[2], w-1, "") + "…"
			break
		}
	}
	d.Summary = strings.Join(rows, "\n")
	return d
}
