package text

import (
	"encoding/json"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"
)

const editDiffLimit = 64 << 10

const editContext = 4

type DiffKind uint8

const (
	Same DiffKind = iota
	Removed
	Added
	Skipped
)

type DiffLine struct {
	Kind DiffKind
	Text string
}

type Change struct {
	Lines          []DiffLine
	Added, Removed int
	TooLong        bool
}

func (c *Change) Shown() bool { return c != nil && (c.TooLong || len(c.Lines) > 0) }

func Diff(arguments json.RawMessage) (Change, bool) {
	var args struct {
		Old *string `json:"old"`
		New *string `json:"new"`
	}
	if json.Unmarshal(arguments, &args) != nil || args.Old == nil || args.New == nil {
		return Change{}, false
	}
	return Compare(*args.Old, *args.New)
}

func Compare(before, after string) (Change, bool) {
	if len(before)+len(after) > editDiffLimit {
		return Change{TooLong: true}, true
	}
	diff, err := udiff.ToUnifiedDiff("", "", before, udiff.Lines(before, after), editContext)
	if err != nil {
		return Change{}, false
	}
	var c Change
	skip := DiffLine{Kind: Skipped, Text: "…"}
	nextOld := 1
	for _, h := range diff.Hunks {
		if h.FromLine > nextOld {
			c.Lines = append(c.Lines, skip)
		}
		nextOld = h.FromLine
		for _, l := range h.Lines {
			text := l.Content
			if t, ok := strings.CutSuffix(text, "\n"); ok {
				text = strings.TrimSuffix(t, "\r")
			}
			d := DiffLine{Text: inert(text)}
			switch l.Kind {
			case udiff.Delete:
				d.Kind = Removed
				c.Removed++
				nextOld++
			case udiff.Insert:
				d.Kind = Added
				c.Added++
			default:
				nextOld++
			}
			c.Lines = append(c.Lines, d)
		}
	}
	lines := strings.Count(before, "\n")
	if before != "" && !strings.HasSuffix(before, "\n") {
		lines++
	}
	if len(diff.Hunks) > 0 && nextOld <= lines {
		c.Lines = append(c.Lines, skip)
	}
	return c, true
}

func diffMark(Kind DiffKind) (sign, cls string) {
	switch Kind {
	case Removed:
		return "- ", "bad"
	case Added:
		return "+ ", "ok"
	case Skipped:
		return "  ", "faint"
	}
	return "  ", "dim"
}

func (c Change) Rows(w int) []Line {
	label := "change"
	if c.TooLong {
		label += " · too long to compare"
	}
	out := []Line{{Segs: []Seg{segment(cut(label, w), "dim")}, SkipCopy: true}}
	for _, d := range c.Lines {
		sign, cls := diffMark(d.Kind)
		for i, segs := range hardWrap([]Seg{segment(d.Text, cls)}, max(1, w-2), max(1, w-2)) {
			row := Line{Segs: segs, OwnCopy: true, Continue: i > 0}
			row.CopyText = row.Plain()
			gutter := "  "
			if i == 0 {
				gutter = sign
				row.CopyText = strings.TrimRight(sign+row.CopyText, " ")
			}
			row.Segs = append([]Seg{segment(gutter, cls)}, segs...)
			out = append(out, row)
		}
	}
	return out
}
