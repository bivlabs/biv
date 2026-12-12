package sessions

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDefaultLabel(t *testing.T) {
	sixty := strings.Repeat("é", 60)
	hangul := strings.Repeat("가", 100)
	japanese := strings.Repeat("日本語の文章です", 15)
	early := "ab " + strings.Repeat("x", 80)
	for _, tc := range []struct{ prompt, want string }{
		{"Fix the login page", "Fix the login page"},
		{"\n \t\nSecond line here\nThird line", "Second line here"},
		{"  a   b\t\tc  ", "a b c"},
		{"a\x00b\x1bc", "a b c"},
		{"\r\nfirst\rsecond", "first"},
		{"bad\xffbyte", "badbyte"},
		{"2024", "2024"},
		{sixty, sixty},
		{hangul, strings.Repeat("가", 60) + "…"},
		{japanese, string([]rune(japanese)[:60]) + "…"},
		{early, string([]rune(early)[:60]) + "…"},
		{"", ""},
		{" \n\t ", ""},
		{"???", ""},
		{"**********\nsecond line", ""},
	} {
		if got := DefaultLabel(tc.prompt); got != tc.want {
			t.Errorf("DefaultLabel(%q) = %q, want %q", tc.prompt, got, tc.want)
		}
	}
	for _, words := range []string{strings.Repeat("word ", 20), strings.Repeat("alpha beta gamma delta ", 5)} {
		folded := strings.Join(strings.Fields(words), " ")
		got := DefaultLabel(words)
		body, cut := strings.CutSuffix(got, "…")
		n := utf8.RuneCountInString(body)
		if !cut || n > 60 || n < 30 || utf8.RuneCountInString(got) > 61 || !strings.HasPrefix(folded, body) || folded[len(body)] != ' ' {
			t.Errorf("DefaultLabel(%q) = %q, want a cut at a space within 61 characters", words, got)
		}
	}
	for _, prompt := range []string{"Fix it", " \x7f\u00a0line\u2028next", hangul, japanese, strings.Repeat("ab ", 70), "a\x00b", "bad\xffbyte"} {
		label := DefaultLabel(prompt)
		if err := (LabelChange{Workspace: "/tmp/work", SessionID: "s", RequestID: "r", Label: label}).Validate(); err != nil {
			t.Errorf("DefaultLabel(%q) = %q breaks the label rules: %v", prompt, label, err)
		}
	}
}
