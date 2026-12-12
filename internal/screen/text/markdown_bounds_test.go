package text

import (
	"strings"
	"testing"
)

func TestMarkdownKeepsEveryWordOfPathologicalMarkup(t *testing.T) {
	plain := func(text string) string {
		var b strings.Builder
		for _, l := range Markdown(text, 1<<16) {
			for _, s := range l.Segs {
				b.WriteString(s.Text)
			}
		}
		return b.String()
	}
	open := strings.Repeat("[", 4000) + "payload"
	if got := plain(open); got != open {
		t.Fatalf("4000 unmatched brackets lost text: %d of %d bytes", len(got), len(open))
	}
	deep := strings.Repeat("[", 2000) + "payload" + strings.Repeat("](destination)", 2000)
	got := plain(deep)
	if !strings.Contains(got, "payload") || strings.Count(got, "destination") != 2000 {
		t.Fatalf("2000 nested links lost text: payload %v, %d destinations", strings.Contains(got, "payload"), strings.Count(got, "destination"))
	}
}
