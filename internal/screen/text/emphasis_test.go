package text

import (
	"slices"
	"strings"
	"testing"
)

func TestStarEmphasisBesideUnspacedLetters(t *testing.T) {
	for _, tc := range []struct{ src, bold, want string }{
		{"이 폴더의 **`index.html`**을 열어요.", "index.html", "이 폴더의 index.html을 열어요."},
		{"한국어**(주석)**입니다", "(주석)", "한국어(주석)입니다"},
		{`**"저장"**을 누르세요`, `"저장"`, `"저장"을 누르세요`},
		{"これは**「重要」**です", "「重要」", "これは「重要」です"},
		{"**굵게**는 그대로", "굵게", "굵게는 그대로"},
	} {
		rows := Markdown(tc.src, 80)
		if got := plainRows(rows); !slices.Equal(got, []string{tc.want}) || !slices.Contains(strings.Fields(segClass(rows, tc.bold)), "b") {
			t.Errorf("%q drew %q with %q as %q", tc.src, got, tc.bold, segClass(rows, tc.bold))
		}
	}
	for _, src := range []string{`a **"b"**c`, "2 * 3 * 4", "snake_case_word", `파일_"이름"_은`} {
		if got := plainRows(Markdown(src, 80)); !slices.Equal(got, []string{src}) {
			t.Errorf("%q no longer stays as written: %q", src, got)
		}
	}
}
