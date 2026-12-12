package evidence

import (
	"fmt"
	"strings"
)

func unified(before, after Entry, limit int) (string, bool) {
	old, current := splitLines(before.Content), splitLines(after.Content)
	prefix := 0
	for prefix < len(old) && prefix < len(current) && old[prefix] == current[prefix] {
		prefix++
	}
	oldEnd, newEnd := len(old), len(current)
	for oldEnd > prefix && newEnd > prefix && old[oldEnd-1] == current[newEnd-1] {
		oldEnd--
		newEnd--
	}
	start := max(0, prefix-3)
	oldStop, newStop := min(len(old), oldEnd+3), min(len(current), newEnd+3)
	var output strings.Builder
	truncated := false
	appendText := func(text string) {
		if truncated {
			return
		}
		part, cut := boundedString(text, limit-output.Len())
		output.WriteString(part)
		truncated = cut
	}
	appendText(fmt.Sprintf("--- %s\n+++ %s\n@@ -%s +%s @@\n",
		diffName("a", before), diffName("b", after),
		hunkRange(start, oldStop-start), hunkRange(start, newStop-start)))
	appendLine := func(prefix, line string) {
		appendText(prefix + line)
		if !strings.HasSuffix(line, "\n") {
			appendText("\n\\ No newline at end of file\n")
		}
	}
	for _, line := range old[start:prefix] {
		appendLine(" ", line)
	}
	for _, line := range old[prefix:oldEnd] {
		appendLine("-", line)
		if truncated {
			break
		}
	}
	for _, line := range current[prefix:newEnd] {
		appendLine("+", line)
		if truncated {
			break
		}
	}
	for _, line := range old[oldEnd:oldStop] {
		appendLine(" ", line)
	}
	return output.String(), truncated
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	result := strings.SplitAfter(string(data), "\n")
	if result[len(result)-1] == "" {
		result = result[:len(result)-1]
	}
	return result
}

func hunkRange(start, count int) string {
	if count == 0 {
		return fmt.Sprintf("%d,0", start)
	}
	return fmt.Sprintf("%d,%d", start+1, count)
}
