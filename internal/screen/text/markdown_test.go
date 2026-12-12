package text

import (
	"slices"
	"strings"
	"testing"
)

func plainRows(rows []Line) []string {
	out := make([]string, len(rows))
	for i, l := range rows {
		out[i] = strings.TrimRight(l.Plain(), " ")
	}
	return out
}

func segClass(rows []Line, text string) string {
	for _, l := range rows {
		for _, s := range l.Segs {
			if s.Text == text {
				return s.Class
			}
		}
	}
	return "missing"
}

func TestMarkdownRendersTheBoundedSubset(t *testing.T) {
	src := strings.Join([]string{
		"# Title",
		"Use `go test` with **care** and *focus*; see [docs](https://go.dev).",
		"- [x] done",
		"  - nested",
		"3) third",
		"> quoted",
		"---",
		"```go",
		"func main() { return } // done",
		"```",
		"~~~json",
		`{"ok": true, "n": 12}`,
		"~~~",
		"```python",
		"def f(): pass",
		"```",
		"| name | 값 |",
		"| --- | ---: |",
		"| a | 1 |",
		"| 가나 | 22 |",
	}, "\n")
	rows := Markdown(src, 70)
	want := []string{
		"Title",
		"Use go test with care and focus; see docs (https://go.dev).",
		"[x] done",
		"    • nested",
		"3) third",
		"┃ quoted",
		strings.Repeat("─", 70),
		"┌ go",
		"│ func main() { return } // done",
		"┌ json",
		`│ {"ok": true, "n": 12}`,
		"┌ python",
		"│ def f(): pass",
		"name  값",
		"────  ──",
		"a      1",
		"가나  22",
	}
	if got := plainRows(rows); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rendered rows:\n%s", strings.Join(got, "\n"))
	}
	for text, cls := range map[string]string{"go test": "sea", "care": "b", "focus": "i", "docs": "acc pre", "func": "acc",
		"// done": "dim", `"ok"`: "acc", "true": "sand", "12": "sand", "def": "acc", "pass": "acc"} {
		if got := segClass(rows, text); got != cls {
			t.Errorf("%q has class %q, want %q", text, got, cls)
		}
	}
	for _, glyph := range []string{"┃", "┌", "│", "↳", "•", "─"} {
		if width(glyph) != 1 {
			t.Errorf("width(%q) = %d", glyph, width(glyph))
		}
	}
}

func TestMarkdownDrawsWhatGoldmarkParses(t *testing.T) {
	src := strings.Join([]string{
		"Title",
		"===",
		`![alt](x.png) <b>raw</b> [ref][1] **open snake_case_name 2*3 \*not em\*`,
		"",
		"    *p = nil",
		"",
		"see https://go.dev now",
		"&amp; &copy; &#65; &#27;[31m ~~old~~ [docs][d]",
		"two",
		"",
		"1. a",
		"1. b",
		"",
		"<div>",
		"<i>kept</i>",
		"</div>",
		"",
		"| a | b |",
		"| --- | --- |",
		"| 1 | 2 | 3 |",
		"",
		"[d]: https://go.dev/doc",
	}, "\n")
	rows := Markdown(src, 90)
	want := []string{
		"Title",
		"alt (x.png) <b>raw</b> [ref][1] **open snake_case_name 2*3 *not em*",
		"",
		"┌ code",
		"│ *p = nil",
		"",
		"see https://go.dev now",
		"& © A ^[[31m old docs (https://go.dev/doc)",
		"two",
		"",
		"1. a",
		"1. b",
		"",
		"<div>",
		"<i>kept</i>",
		"</div>",
		"",
		"| a | b |",
		"| --- | --- |",
		"| 1 | 2 | 3 |",
	}
	if got := plainRows(rows); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rendered rows:\n%s", strings.Join(got, "\n"))
	}
	for text, cls := range map[string]string{"Title": "acc b", "alt": "acc pre", " (x.png)": "dim", "old": "s",
		"docs": "acc pre", " (https://go.dev/doc)": "dim", "https://go.dev": "acc pre"} {
		if got := segClass(rows, text); got != cls {
			t.Errorf("%q has class %q, want %q", text, got, cls)
		}
	}
}

func TestStreamingFenceStaysReadableAndInert(t *testing.T) {
	if got := plainRows(Markdown("Here:\n```go\nfunc main() {", 60)); strings.Join(got, "|") != "Here:|┌ go · open|│ func main() {" {
		t.Fatalf("open fence: %q", got)
	}
	if got := plainRows(Markdown("Here:\n```go\nfunc main() {\n}\n```\nDone.", 60)); strings.Join(got, "|") != "Here:|┌ go|│ func main() {|│ }|Done." {
		t.Fatalf("closed fence: %q", got)
	}
	rows := Markdown("Run:\n```go\n\tx := 1 // \x1b]52;c;ZXZpbA==\x07", 60)
	if got := strings.Join(plainRows(rows), "|"); got != "Run:|┌ go · open|│     x := 1 // ^[]52;c;ZXZpbA==^G" {
		t.Fatalf("streaming code: %q", got)
	}
}

func TestWrappedCodeCopiesWhole(t *testing.T) {
	long := `fmt.Println("` + strings.Repeat("abcdefghij", 12) + `")`
	rows := Markdown("```go\n"+long+"\n```", 56)
	if len(rows) < 3 || !rows[0].SkipCopy {
		t.Fatalf("expected a fence label and wrapped code: %+v", rows)
	}
	var copied strings.Builder
	for i, row := range rows[1:] {
		if !row.OwnCopy || row.Continue != (i > 0) || (i > 0 && !strings.HasPrefix(row.Plain(), "│ ↳ ")) {
			t.Fatalf("code row %d: %+v", i, row)
		}
		copied.WriteString(row.CopyText)
	}
	if copied.String() != long {
		t.Fatalf("selection copied %q, want %q", copied.String(), long)
	}
}

func TestWrapNeverExceedsTheWidth(t *testing.T) {
	for w := 3; w <= 12; w++ {
		for _, word := range []string{strings.Repeat("x", w+1), strings.Repeat("가", w/2+1)} {
			rows := wrap(word, w)
			if strings.Join(rows, "") != word {
				t.Fatalf("wrap(%q, %d) lost text: %q", word, w, rows)
			}
			for _, r := range rows {
				if width(r) > w {
					t.Fatalf("wrap(%q, %d) has a row %d cells wide", word, w, width(r))
				}
			}
		}
	}
}

func TestMarkdownKeepsItsDrawingRulesOnGoldmarksTree(t *testing.T) {
	wide := "| " + strings.Repeat("w", 35) + " | " + strings.Repeat("v", 35) + " |\n| - | - |\n| a | b |"
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"a fence without info right after text", "text\n```\nx\n```\nnext", []string{"text", "┌ code", "│ x", "next"}},
		{"a blank line before such a fence", "text\n\n```\nx\n```", []string{"text", "", "┌ code", "│ x"}},
		{"an empty item counts on from the start", "5.\n6. b", []string{"5.", "6. b"}},
		{"an ordered task item", "1. [x] done", []string{"1. [x] done"}},
		{"an open fence in a quote", "> ```go\n> x", []string{"┃ ┌ go · open", "┃ │ x"}},
		{"a closed fence in a quote", "> ```go\n> x\n> ```", []string{"┃ ┌ go", "┃ │ x"}},
		{"an HTML comment keeps its closing line", "<!--\nhidden\n-->", []string{"<!--", "hidden", "-->"}},
		{"inline HTML over two lines", "a <span\nclass='x'>b</span>", []string{"a <span", "class='x'>b</span>"}},
		{"a code span with a backtick", "``a`b``", []string{"a`b"}},
		{"escapes stay in code", "`a\\*b`", []string{"a\\*b"}},
		{"a link whose text is its address", "[https://x.io](https://x.io)", []string{"https://x.io"}},
		{"an unclosed fence with only its info", "```go", []string{"┌ go · open"}},
		{"a blank line before a fence with info", "text\n\n```go\nx\n```", []string{"text", "", "┌ go", "│ x"}},
		{"a code span over two lines", "`a\nb`", []string{"a b"}},
		{"a loose list keeps its blank lines", "- a\n\n- b", []string{"• a", "", "• b"}},
		{"a blank line inside a quote", "> a\n>\n> b", []string{"┃ a", "┃", "┃ b"}},
		{"a rule after a blank line", "a\n\n---", []string{"a", "", strings.Repeat("─", 70)}},
		{"two fences with info in a row", "```go\nx\n```\n```go\ny\n```", []string{"┌ go", "│ x", "┌ go", "│ y"}},
		{"two fences without info in a row", "```\nx\n```\n```\ny\n```", []string{"┌ code", "│ x", "┌ code", "│ y"}},
		{"link text over two lines that is its address", "[a\nb](<a b>)", []string{"a", "b"}},
		{"a centred column", "| abc | b |\n| :-: | - |\n| x | yyy |", []string{"abc  b", "───  ───", " x   yyy"}},
	} {
		if got := plainRows(Markdown(tc.src, 70)); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
	for _, cols := range []int{60, 70} {
		got := strings.Join(plainRows(Markdown(wide, cols)), "\n")
		if strings.Contains(got, "| - | - |") || strings.Count(got, "w") != 35 ||
			strings.Count(got, "v") != 35 || strings.Count(got, "a") != 1 || strings.Count(got, "b") != 1 {
			t.Errorf("%d-column table lost a header or value:\n%s", cols, got)
		}
	}
	if rows := plainRows(Markdown(strings.Repeat(">", 10)+" deep", 70)); len(rows) != 1 || strings.Count(rows[0], "┃") != 9 || !strings.HasSuffix(rows[0], "deep") {
		t.Errorf("ten quotes deep: %q", rows)
	}
	rows := Markdown("## Sub\n### Deep\n\n| abc | b |\n| - | - |\n| x | y |", 70)
	for text, cls := range map[string]string{"Sub": "acc b", "Deep": "b", "abc": "b", "x": ""} {
		if got := segClass(rows, text); got != cls {
			t.Errorf("%q has class %q, want %q", text, got, cls)
		}
	}
	deep := strings.Repeat("**a ", 12) + "x" + strings.Repeat(" a**", 12)
	for _, l := range Markdown(deep, 200) {
		for _, sg := range l.Segs {
			if strings.Contains(sg.Text, "x") && strings.Count(sg.Class, "b") != mdMaxDepth {
				t.Errorf("the innermost words have class %q, want %d levels", sg.Class, mdMaxDepth)
			}
		}
	}
}

func TestWideMarkdownTablesKeepValuesAndRecordOrder(t *testing.T) {
	source := "| Name | Description | Result |\n| --- | --- | --- |\n" +
		"| FirstRecord | " + strings.Repeat("가", 80) + " | first\\|value |\n" +
		"| SecondRecord | " + strings.Repeat("나", 80) + " | second-value |"
	for _, cols := range []int{60, 80, 120} {
		rows := Markdown(source, cols)
		text := strings.Join(plainRows(rows), "\n")
		if strings.Contains(text, "| --- |") || strings.Index(text, "FirstRecord") < 0 ||
			strings.Index(text, "SecondRecord") < strings.Index(text, "FirstRecord") {
			t.Fatalf("%d-column table lost its readable record order:\n%s", cols, text)
		}
		for _, value := range []string{"FirstRecord", "SecondRecord", "first|value", "second-value"} {
			if strings.Count(text, value) != 1 {
				t.Errorf("%d-column table did not preserve %q once:\n%s", cols, value, text)
			}
		}
		if strings.Count(text, "가") != 80 || strings.Count(text, "나") != 80 {
			t.Fatalf("%d-column table lost or duplicated a wrapped value", cols)
		}
		for _, row := range rows {
			if width(row.Plain()) > cols {
				t.Errorf("%d-column table overflow: %q", cols, row.Plain())
			}
		}
	}
}

func TestMarkdownPreservesSegmentOrderAcrossWideWrap(t *testing.T) {
	rows := Markdown("가나 **bold** `x`", 9)
	want := [][]Seg{
		{{"가나 ", ""}, {"bold", "b"}},
		{{"x", "sea"}},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows: %+v", rows)
	}
	for i := range rows {
		if !slices.Equal(rows[i].Segs, want[i]) {
			t.Errorf("row %d: %+v, want %+v", i, rows[i].Segs, want[i])
		}
	}
}
