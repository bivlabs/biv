package present

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/bivlabs/biv/core/protocol"
	"golang.org/x/text/width"
)

var (
	reserved = regexp.MustCompile(`\b(RECCE|BUILD|FRAGORD|AO|REACHBACK|SITUATION|MISSION|EXECUTION|SUSTAINMENT|TASK|PHASE|ASSESS|ACCOMPLISHED|AAR|PASS|FAIL|BLOCKED|UNVERIFIED)\b`)
	runID    = regexp.MustCompile(`\b([A-Z2-7]{26}|[0-9A-HJKMNP-TV-Z]{26}|[a-f0-9]{64})\b`)
	dump     = regexp.MustCompile(`^(&?\{|&?([[:word:]]+\.)?[[:word:]]+\{|map\[|\[\][[:word:]]+\{)`)
)

func CheckDisplay(d protocol.Display) error {
	for _, field := range []struct{ name, value string }{
		{"title", d.Title}, {"doing", d.Doing}, {"done", d.Done}, {"summary", d.Summary}, {"next", d.Next},
	} {
		if word := reserved.FindString(field.value); word != "" {
			return fmt.Errorf("display.%s: reserved word %s", field.name, word)
		}
		if runID.MatchString(field.value) {
			return fmt.Errorf("display.%s: run identifier", field.name)
		}
		text := strings.TrimSpace(field.value)
		if dump.MatchString(text) || strings.HasPrefix(text, "[") && json.Valid([]byte(text)) {
			return fmt.Errorf("display.%s: raw record", field.name)
		}
	}
	return nil
}

func CheckDisplayWidth(d protocol.Display) error {
	for _, f := range []struct {
		name, text   string
		lines, cells int
	}{
		{"title", d.Title, 1, 48}, {"doing", d.Doing, 1, 60}, {"done", d.Done, 1, 60},
		{"summary", d.Summary, 3, 88}, {"next", d.Next, 1, 88},
	} {
		lines := strings.Split(f.text, "\n")
		if len(lines) > f.lines {
			return fmt.Errorf("display.%s: %d lines (max %d)", f.name, len(lines), f.lines)
		}
		for i, line := range lines {
			cells := 0
			for _, r := range line {
				n := runeCells(r)
				if n < 0 {
					return fmt.Errorf("display.%s: unexpected %U", f.name, r)
				}
				cells += n
			}
			if cells > f.cells {
				return fmt.Errorf("display.%s line %d: %d cells (max %d)", f.name, i+1, cells, f.cells)
			}
		}
	}
	return nil
}

func runeCells(r rune) int {
	switch {
	case unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp):
		return -1
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}
