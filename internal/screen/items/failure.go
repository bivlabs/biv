package items

import (
	"cmp"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
)

func FailureLine(d p.Display, unknown bool, language string, width int, t theme.Theme) string {
	w := max(2, width-2)
	d = parts.BoundDisplay(d, w)
	cause := cmp.Or(d.Done, d.Title, d.Summary)
	next := d.Next
	mark, style := "✗ ", t.Bad
	if unknown {
		mark, style = "? ", t.Warn
		cause, next = "Biv couldn't confirm the result.", "Check what changed first."
		if language == "ko" {
			cause, next = "결과를 확인하지 못했어요.", "어디까지 바뀌었는지 먼저 확인해 주세요."
		}
		cause = cmp.Or(d.Done, cause)
	} else {
		if cause == "" {
			cause = "Work stopped."
			if language == "ko" {
				cause = "작업이 멈췄어요."
			}
		}
		if next == "" {
			next = "Check what changed."
			if language == "ko" {
				next = "바뀐 내용을 확인해 주세요."
			}
		}
	}
	cause = strings.Join(strings.Fields(cause), " ")
	space := w - 1
	cw := min(cells(cause), max(space/2, space-cells(next)))
	return "  " + style.Render(mark) + t.Ink.Render(label(cause, cw)) + " " + t.Dim.Render(label(next, space-cw))
}
