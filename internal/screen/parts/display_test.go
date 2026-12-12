package parts

import (
	"strings"
	"testing"
	"unicode/utf8"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

func TestDisplayFieldBudgets(t *testing.T) {
	for _, char := range []string{"A", "한"} {
		for _, width := range []int{55, 76, 110} {
			long := strings.Repeat(char, 400) + "\nsecret suffix"
			d := BoundDisplay(p.Display{Title: long, Doing: long, Done: long, Next: long, Summary: long}, width)
			for _, field := range []struct {
				text string
				cap  int
			}{{d.Title, 48}, {d.Doing, 60}, {d.Done, 60}, {d.Next, width}} {
				if !utf8.ValidString(field.text) || strings.Contains(field.text, "\n") || !strings.HasSuffix(field.text, "…") || ansi.StringWidth(field.text) != min(width, field.cap) {
					t.Fatalf("%d cells: %q", field.cap, field.text)
				}
			}
			rows := strings.Split(d.Summary, "\n")
			if len(rows) != 3 || !strings.HasSuffix(rows[2], "…") {
				t.Fatalf("summary rows: %q", rows)
			}
			for _, row := range rows {
				if ansi.StringWidth(row) > min(88, width) || !utf8.ValidString(row) {
					t.Fatalf("summary overflow: %q", row)
				}
			}
		}
	}
	if got := BoundDisplay(p.Display{Summary: "one\ntwo\nthree\nfour"}, 88).Summary; got != "one\ntwo\nthree…" {
		t.Fatal(got)
	}
}
