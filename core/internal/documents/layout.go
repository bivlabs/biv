package documents

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const partBytes = MaxTextBytes - 64<<10

type section struct {
	title, text string
}

func layout(header, unit string, total, first int, given bool, sections []section) (string, int, []string) {
	last := first + len(sections) - 1
	room := MaxTextBytes - len(heading(header, unit, total, first, last))
	var body strings.Builder
	shown := 0
	for i, s := range sections {
		mark := fmt.Sprintf("--- %s %d ---", unit, first+i)
		if s.title != "" {
			mark = fmt.Sprintf("--- %s %d: %s ---", unit, first+i, s.title)
		}
		block := "\n" + mark + "\n" + s.text + "\n"
		if body.Len()+len(block) > room {
			if shown == 0 {
				body.WriteString(cut(block, room-256))
				fmt.Fprintf(&body, "\n[The rest of %s %d was left out to stay within 1 MiB of text.]\n", unit, first)
				shown = 1
			}
			break
		}
		body.WriteString(block)
		shown++
	}
	var notes []string
	if shown < len(sections) {
		notes = append(notes, leftOut(unit, first+shown, last, "left out to stay within 1 MiB of text"))
	}
	if !given && total > last {
		notes = append(notes, leftOut(unit, last+1, total, "not read"))
	}
	return heading(header, unit, total, first, first+shown-1) + body.String(), shown, notes
}

func heading(header, unit string, total, first, last int) string {
	return fmt.Sprintf("%s, %s. %s %s.\n", header, count(total, unit), units(unit, first, last), plural(last-first+1, "follows", "follow"))
}

func paged(kind, header, unit string, total int, request Request, read func(int) (section, error)) (Result, error) {
	if request.Images {
		return Result{}, fmt.Errorf("%w: images:true applies to PDFs and notebooks", ErrRequest)
	}
	first, last, given, err := pageRange(request.Pages)
	switch {
	case err != nil:
		return Result{}, err
	case total == 0 && !given:
		return Result{Kind: kind, Text: fmt.Sprintf("%s with no %ss.\n", header, unit)}, nil
	case first > total:
		return Result{}, fmt.Errorf("%w: the %s has %s", ErrRequest, header, count(total, unit))
	}
	last = min(last, total)
	sections := make([]section, 0, last-first+1)
	for i := first; i <= last; i++ {
		s, err := read(i - 1)
		if err != nil {
			return Result{}, err
		}
		sections = append(sections, s)
	}
	text, _, notes := layout(header, unit, total, first, given, sections)
	return Result{Kind: kind, Text: withNotes(text, notes)}, nil
}

func whole(kind, header, text string, request Request) (Result, error) {
	parts := split(text, partBytes)
	if len(parts) == 1 && request.Pages == "" && !request.Images {
		return Result{Kind: kind, Text: header + ".\n\n" + text + "\n"}, nil
	}
	return paged(kind, header, "part", len(parts), request, func(i int) (section, error) {
		return section{text: parts[i]}, nil
	})
}

func withNotes(text string, notes []string) string {
	if len(notes) == 0 {
		return text
	}
	return text + "\n" + strings.Join(notes, "\n") + "\n"
}

func leftOut(unit string, first, last int, why string) string {
	n := last - first + 1
	return fmt.Sprintf("%s %s %s; read %s with pages %q.", units(unit, first, last), plural(n, "was", "were"), why,
		plural(n, "it", "them"), span(first, min(last, first+MaxPages-1)))
}

func units(unit string, first, last int) string {
	name := strings.ToUpper(unit[:1]) + unit[1:]
	if first != last {
		name += "s"
	}
	return name + " " + span(first, last)
}

func count(n int, unit string) string {
	return strconv.Itoa(n) + " " + plural(n, unit, unit+"s")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func span(first, last int) string {
	if first == last {
		return strconv.Itoa(first)
	}
	return strconv.Itoa(first) + "-" + strconv.Itoa(last)
}

func cut(text string, n int) string {
	if len(text) <= n {
		return text
	}
	if i := strings.LastIndexByte(text[:n], '\n'); i > 0 {
		return text[:i+1]
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

func split(text string, size int) []string {
	var parts []string
	for len(text) > size {
		part := cut(text, size)
		parts = append(parts, strings.TrimRight(part, "\n"))
		text = text[len(part):]
	}
	return append(parts, text)
}
