package present

import (
	"strings"
	"testing"
)

func TestProblemReportDroppedCountsOne(t *testing.T) {
	for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
		say := ProblemReportWords(lang)
		one := strings.ReplaceAll(words[problemReportDroppedOne].Summary, "#1", "1")
		two := strings.ReplaceAll(words[problemReportDropped].Summary, "#1", "2")
		if say.Dropped(1) != one || say.Dropped(2) != two {
			t.Fatalf("%s: %q, %q", lang, say.Dropped(1), say.Dropped(2))
		}
	}
}
