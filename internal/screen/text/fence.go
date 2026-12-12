package text

import "strings"

func Highlight(info string, body []string, closed bool, w int) []Line {
	lang, _, _ := strings.Cut(info, " ")
	size := 0
	for _, l := range body {
		size += len(l) + 1
	}
	hl, note := fenceColour(lang, size, closed)
	label := lang
	if lang == "" {
		label = "code"
	}
	if note != "" {
		label += " · " + note
	}
	if !closed {
		label += " · open"
	}
	out := []Line{{Segs: []Seg{segment("┌ "+cut(label, w-2), "dim")}, SkipCopy: true}}
	for _, segs := range codeSegs(body, hl) {
		out = append(out, codeRows(segs, w)...)
	}
	return out
}

func codeRows(segs []Seg, w int) []Line {
	var out []Line
	for i, piece := range hardWrap(segs, w-2, w-4) {
		lead := []Seg{segment("│ ", "faint")}
		if i > 0 {
			lead = append(lead, segment("↳ ", "faint"))
		}
		var text strings.Builder
		for _, s := range piece {
			text.WriteString(s.Text)
		}
		out = append(out, Line{Segs: append(lead, piece...), CopyText: text.String(), OwnCopy: true, Continue: i > 0})
	}
	return out
}
