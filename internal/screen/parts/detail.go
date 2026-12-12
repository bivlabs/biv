package parts

import (
	"fmt"
	"strings"
	"time"
)

func StepClock(c Copy, at time.Time, took time.Duration) string {
	if at.IsZero() {
		return ""
	}
	clock := at.Local().Format(time.TimeOnly)
	if took <= 0 {
		return clock
	}
	if took < time.Second {
		if c.Detail.UnderSecond == "" {
			return clock
		}
		return clock + " · " + c.Detail.UnderSecond
	}
	return clock + " · " + c.Footer.Elapsed(int(took/time.Second))
}

func (f Frame) DetailRoom() int { return max(1, f.Height-4) }

func (f Frame) DetailFrame(body []string, position, total int, open bool, notice string) string {
	c, t := f.Copy.Detail, f.Theme
	bar := f
	bar.Full = true
	left := t.Pill(brand, true) + bar.bar(t.Ink.Bold(true)).Render(" "+c.Title)
	right := bar.bar(t.Dim).Render(fmt.Sprintf("%s %d / %d", c.Item, position, total))
	header := []string{bar.split(left, right), ""}
	keys := c.Scroll + " · " + f.EscHint(c.Back)
	if open {
		keys = f.Copy.OpenResult + " · " + keys
	}
	rule := t.Border
	if t.Border.Render("─") == "─" {
		rule = t.Faint
	}
	bottom := []string{rule.Render(strings.Repeat("─", f.Width)), bar.split("", bar.bar(t.Dim).Render(keys))}
	if notice != "" {
		bottom = append([]string{notice}, bottom...)
	}
	return f.Join(header, body, nil, bottom, true)
}
