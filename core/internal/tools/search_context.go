package tools

import (
	"fmt"
	"slices"
	"strings"
)

const maxContextLines = 5

func surroundingLines(text string, start, end, n int) (before, after []string) {
	for at := start; len(before) < n && at > 0; {
		prev := strings.LastIndexByte(text[:at-1], '\n') + 1
		before = append(before, contextLine(text[prev:at-1]))
		at = prev
	}
	slices.Reverse(before)
	for at := end; len(after) < n && at+1 < len(text); {
		line, _, _ := strings.Cut(text[at+1:], "\n")
		after = append(after, contextLine(line))
		at += 1 + len(line)
	}
	return before, after
}

func contextLine(line string) string {
	preview, _ := matchPreview(line, 0)
	return preview
}

func (m fileMatch) text() string {
	suffix := ""
	if m.Truncated {
		suffix = " [line truncated]"
	}
	return fmt.Sprintf("%s:%d:%s%s", m.Path, m.Line, m.Preview, suffix)
}

func (s searchPage) matchLines() []string {
	lines := make([]string, 0, len(s.Matches)+2)
	lastPath, lastLine := "", 0
	for i, m := range s.Matches {
		first := m.Line - len(m.Before)
		if s.context > 0 && i > 0 && (m.Path != lastPath || first > lastLine+1) {
			lines = append(lines, "--")
		}
		for j, b := range m.Before {
			if n := first + j; m.Path != lastPath || n > lastLine {
				lines = append(lines, fmt.Sprintf("%s-%d-%s", m.Path, n, b))
			}
		}
		lines = append(lines, m.text())
		lastPath, lastLine = m.Path, m.Line
		for j, a := range m.After {
			n := m.Line + 1 + j
			if i+1 < len(s.Matches) && s.Matches[i+1].Path == m.Path && n >= s.Matches[i+1].Line {
				break
			}
			lines = append(lines, fmt.Sprintf("%s-%d-%s", m.Path, n, a))
			lastLine = n
		}
	}
	return lines
}

func (s searchPage) countLine() string {
	if *s.Complete {
		return fmt.Sprintf("[search counted %d matching lines in all; %d left out]", *s.Total, *s.LeftOut)
	}
	return fmt.Sprintf("[search counted %d matching lines before its scan limit; %d left out; more may follow]", *s.Total, *s.LeftOut)
}
