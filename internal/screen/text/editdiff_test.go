package text

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func editArgs(t *testing.T, path, old, new string) string {
	t.Helper()
	q := func(s string) string {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	return fmt.Sprintf(`{"path":%s,"old":%s,"new":%s}`, q(path), q(old), q(new))
}

var longText = strings.Repeat("a line of text\n", editDiffLimit/15+1)

func diffOf(c Change) string {
	var b strings.Builder
	for _, l := range c.Lines {
		b.WriteString(map[DiffKind]string{Same: " ", Removed: "-", Added: "+", Skipped: ""}[l.Kind] + l.Text + "\n")
	}
	return b.String()
}

func numberedLines(n int, changed map[int]string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if l, ok := changed[i]; ok {
			b.WriteString(l + "\n")
			continue
		}
		fmt.Fprintf(&b, "l%d\n", i)
	}
	return b.String()
}

func TestAnEditsChangeComparesItsOwnOldAndNewText(t *testing.T) {
	for _, tc := range []struct {
		name, old, new, want string
		added, removed       int
	}{
		{"a line replaced", "a\nb\nc\n", "a\nB\nc\n", " a\n-b\n+B\n c\n", 1, 1},
		{"a line added, its tab as spaces", "if x {\n}\n", "if x {\n\treturn\n}\n", " if x {\n+    return\n }\n", 1, 0},
		{"no line feed at the end", "f(a)", "f(b)", "-f(a)\n+f(b)\n", 1, 1},
		{"CRLF lines", "a\r\nb\r\n", "a\r\nc\r\n", " a\n-b\n+c\n", 1, 1},
		{"control bytes inert", "x\x1b[2Jy\n", "z\n", "-x^[[2Jy\n+z\n", 1, 1},
		{"four unchanged lines around a change, the rest left out", numberedLines(20, nil), numberedLines(20, map[int]string{10: "L10"}),
			"…\n l6\n l7\n l8\n l9\n-l10\n+L10\n l11\n l12\n l13\n l14\n…\n", 1, 1},
		{"lines left out between distant changes", numberedLines(20, nil), numberedLines(20, map[int]string{2: "L2", 19: "L19"}),
			" l1\n-l2\n+L2\n l3\n l4\n l5\n l6\n…\n l15\n l16\n l17\n l18\n-l19\n+L19\n l20\n", 2, 2},
		{"an unterminated last line left out", "x\nl2\nl3\nl4\nl5\nl6", "X\nl2\nl3\nl4\nl5\nl6", "-x\n+X\n l2\n l3\n l4\n l5\n…\n", 1, 1},
		{"nothing changed", "same\n", "same\n", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, ok := Diff(json.RawMessage(editArgs(t, "a.go", tc.old, tc.new)))
			if !ok || c.TooLong {
				t.Fatalf("no change: ok %v, too long %v", ok, c.TooLong)
			}
			if got := diffOf(c); got != tc.want || c.Added != tc.added || c.Removed != tc.removed {
				t.Fatalf("change +%d -%d:\n%s\nwant +%d -%d:\n%s", c.Added, c.Removed, got, tc.added, tc.removed, tc.want)
			}
		})
	}
	long, ok := Diff(json.RawMessage(editArgs(t, "a.go", longText, "b")))
	if !ok || !long.TooLong || long.Lines != nil || long.Added+long.Removed != 0 {
		t.Fatalf("an edit over the limit was compared: %+v", long)
	}
	for _, args := range []string{`{"path":"a.go"}`, `{"path":"a.go","old":"x"}`, `not json`} {
		if _, ok := Diff(json.RawMessage(args)); ok {
			t.Fatalf("arguments without old and new text made a change: %s", args)
		}
	}
}

func TestDiffDetailsKeepSignsAndClasses(t *testing.T) {
	c, ok := Diff(json.RawMessage(editArgs(t, "a.go", "x := 1\nreturn x\n", "x := 2\nreturn x\n")))
	if !ok || !c.Shown() || c.Added != 1 || c.Removed != 1 {
		t.Fatalf("edit: %+v, ok %v", c, ok)
	}
	want := [][]Seg{
		{{"change", "dim"}},
		{{"- ", "bad"}, {"x := 1", "bad"}},
		{{"+ ", "ok"}, {"x := 2", "ok"}},
		{{"  ", "dim"}, {"return x", "dim"}},
	}
	rows := c.Rows(80)
	if len(rows) != len(want) {
		t.Fatalf("rows: %+v", rows)
	}
	for i, row := range rows {
		if !slices.Equal(row.Segs, want[i]) {
			t.Errorf("row %d: %+v, want %+v", i, row.Segs, want[i])
		}
	}
	c, ok = Diff(json.RawMessage(editArgs(t, "c.go", longText, "b")))
	if !ok || !c.Shown() || strings.Join(plainRows(c.Rows(80)), "|") != "change · too long to compare" {
		t.Fatalf("oversize edit: %+v, ok %v", c, ok)
	}
}

func TestAWideChangeLineWrapsUnderItsText(t *testing.T) {
	c := Change{Lines: []DiffLine{{Added, strings.Repeat("w", 40)}, {Skipped, "…"}}}
	rows := c.Rows(28)
	if len(rows) != 4 || !rows[0].SkipCopy {
		t.Fatalf("not a header and three rows: %d", len(rows))
	}
	first, next := rows[1], rows[2]
	if !strings.HasSuffix(first.Plain(), "+ "+strings.Repeat("w", 26)) || !strings.HasSuffix(next.Plain(), "  "+strings.Repeat("w", 14)) {
		t.Fatalf("the wide line does not wrap under its Text:\n%q\n%q", first.Plain(), next.Plain())
	}
	if first.CopyText != "+ "+strings.Repeat("w", 26) || first.Continue || next.CopyText != strings.Repeat("w", 14) || !next.Continue {
		t.Fatalf("a selection would not copy the wide line as one diff line: %q %v / %q %v", first.CopyText, first.Continue, next.CopyText, next.Continue)
	}
	if !strings.HasSuffix(rows[3].Plain(), "  …") || segClass(rows[3:], "…") != "faint" {
		t.Fatalf("left-out lines are not a faint …: %q", rows[3].Plain())
	}
}
