package parts

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestFitText(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		width int
		want  string
	}{
		{
			name:  "empty and whitespace only",
			text:  "  \n\t\r\n  ",
			width: 44,
			want:  "",
		},
		{
			name:  "non-positive width",
			text:  "keep it short",
			width: 0,
			want:  "",
		},
		{
			name:  "width one trims to ellipsis",
			text:  "가나다",
			width: 1,
			want:  "…",
		},
		{
			name:  "collapses newlines tabs and ANSI without ellipsis when fitting",
			text:  "\x1b[31mkeep\x1b[m   the   summary\n\tunder   three lines",
			width: 44,
			want:  "keep the summary under three lines",
		},
		{
			name:  "exact cell width stays verbatim",
			text:  strings.Repeat("a", 44),
			width: 44,
			want:  strings.Repeat("a", 44),
		},
		{
			name:  "english backs up to word boundary",
			text:  "keep the summary under three short lines and skip the footer note",
			width: 44,
			want:  "keep the summary under three short lines…",
		},
		{
			name:  "korean 2-cell width backs up to word boundary",
			text:  "모든 금액을 원화로 적고 세 줄 이내로 차분하게 정리해 주세요",
			width: 44,
			want:  "모든 금액을 원화로 적고 세 줄 이내로…",
		},
		{
			name:  "strips trailing comma after word-boundary backup",
			text:  "use plain tables, without nested columns or footnotes",
			width: 21,
			want:  "use plain tables…",
		},
		{
			name:  "strips trailing open paren before ellipsis",
			text:  "use plain tables (no nested columns or footnotes)",
			width: 19,
			want:  "use plain tables…",
		},
		{
			name:  "strips trailing middle dot before ellipsis",
			text:  "first item · second very long item that overflows",
			width: 16,
			want:  "first item…",
		},
		{
			name:  "long unspaced token fills width instead of shrinking below half",
			text:  "https://example.com/very/long/path/without/any/spaces/at/all",
			width: 24,
			want:  "https://example.com/ver…",
		},
		{
			name:  "short prefix before long token keeps half-width threshold",
			text:  "ok " + strings.Repeat("x", 60),
			width: 24,
			want:  "ok " + strings.Repeat("x", 20) + "…",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := FitText(tc.text, tc.width)
			if got != tc.want {
				t.Errorf("FitText(%q, %d) = %q (width %d), want %q (width %d)",
					tc.text, tc.width, got, ansi.StringWidth(got), tc.want, ansi.StringWidth(tc.want))
			}
			if tc.width > 0 && ansi.StringWidth(got) > tc.width {
				t.Errorf("FitText width %d exceeds %d: %q", ansi.StringWidth(got), tc.width, got)
			}
		})
	}

	for _, tc := range []struct {
		name string
		text string
	}{
		{"1000-char en", strings.Repeat("please keep every table simple and calm\n", 26)},
		{"1000-char ko", strings.Repeat("모든 표는 간결하고 차분하게 정리해 주세요\n", 44)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := FitText(tc.text, 44)
			if strings.ContainsAny(got, "\r\n\t") {
				t.Errorf("FitText leaked control whitespace: %q", got)
			}
			if w := ansi.StringWidth(got); w == 0 || w > 44 {
				t.Errorf("FitText width = %d, want 1..44: %q", w, got)
			}
			if !strings.HasSuffix(got, "…") {
				t.Errorf("FitText long input missing ellipsis: %q", got)
			}
			if strings.HasSuffix(strings.TrimSuffix(got, "…"), " ") {
				t.Errorf("FitText left space before ellipsis: %q", got)
			}
		})
	}
}
