package text

import (
	"strings"
	"testing"
)

func TestCodeBlockColoursOtherLanguagesWithChroma(t *testing.T) {
	for _, tc := range []struct {
		lang string
		body []string
		want map[string]string
	}{
		{"python", []string{"def f(x=1):", `    """Doc."""`, `    s = "가나"`, "    return None  # done"},
			map[string]string{"def": "acc", "1": "sand", `"""Doc."""`: "sea", `"가나"`: "sea", "return": "acc", "None": "sand", "# done": "dim"}},
		{"diff", []string{"diff --git a/f b/f", "@@ -1 +1 @@", "-old line", "+new line"},
			map[string]string{"diff --git a/f b/f": "acc", "@@ -1 +1 @@": "acc", "-old line": "bad", "+new line": "ok"}},
		{"html", []string{`<div class="x">hi</div>`}, map[string]string{"div": "acc", `"x"`: "sea"}},
		{"python", []string{"x = 1\r", "y = 'a'"}, map[string]string{"1": "sand", "'a'": "sea"}},
	} {
		rows := Highlight(tc.lang, tc.body, true, 70)
		if got := plainRows(rows)[0]; got != "┌ "+tc.lang {
			t.Errorf("%s: label %q", tc.lang, got)
		}
		for text, cls := range tc.want {
			if got := segClass(rows, text); got != cls {
				t.Errorf("%s: %q has class %q, want %q", tc.lang, text, got, cls)
			}
		}
	}
}

func TestCodeBlockSaysWhyCodeStaysPlain(t *testing.T) {
	long := strings.Split(strings.Repeat("x = 1\n", chromaLimit/6+1), "\n")
	for _, tc := range []struct {
		lang   string
		body   []string
		closed bool
		label  string
	}{
		{"nosuchlang", []string{"def f(): pass"}, true, "┌ nosuchlang · not highlighted"},
		{"text", []string{"def f(): pass"}, true, "┌ text · not highlighted"},
		{"python", []string{"def f(): pass"}, false, "┌ python · open"},
		{"python", long, true, "┌ python · too long to highlight"},
	} {
		rows := Highlight(tc.lang, tc.body, tc.closed, 70)
		if got := plainRows(rows)[0]; got != tc.label {
			t.Errorf("label %q, want %q", got, tc.label)
		}
		for _, l := range rows[1:] {
			for _, s := range l.Segs {
				if s.Class != "" && s.Class != "faint" {
					t.Fatalf("%s: %q has class %q, want none", tc.label, s.Text, s.Class)
				}
			}
		}
	}
}

func TestCodeBlockLexesABlockOnce(t *testing.T) {
	lexed := func() int {
		chromaMemo.Lock()
		defer chromaMemo.Unlock()
		return chromaMemo.lexed
	}
	body := []string{"fn lexed_once() { let n = 42; }"}
	before := lexed()
	Highlight("rust", body, true, 70)
	Highlight("rust", body, true, 40)
	if n := lexed() - before; n != 1 {
		t.Fatalf("the block was lexed %d times, want once", n)
	}
}

func TestCodeBlockColoursOpenGoAndJSONAsBefore(t *testing.T) {
	for _, tc := range []struct{ lang, line, text, cls string }{
		{"go", "func f() {}", "func", "acc"},
		{"json", `{"n": 12}`, "12", "sand"},
	} {
		rows := Highlight(tc.lang, []string{tc.line}, false, 70)
		if got := plainRows(rows)[0]; got != "┌ "+tc.lang+" · open" {
			t.Errorf("label %q", got)
		}
		if got := segClass(rows, tc.text); got != tc.cls {
			t.Errorf("open %s: %q has class %q, want %q", tc.lang, tc.text, got, tc.cls)
		}
	}
}

func TestCodeBlockMemoKeepsWithinItsLimit(t *testing.T) {
	limit := chromaMemoLimit
	t.Cleanup(func() { chromaMemoLimit = limit })
	chromaMemoLimit = 40
	Highlight("rust", []string{"fn first_block() {}"}, true, 70)
	Highlight("rust", []string{"fn second_block() {}"}, true, 70)
	chromaMemo.Lock()
	defer chromaMemo.Unlock()
	if len(chromaMemo.spans) != 1 || chromaMemo.size > chromaMemoLimit {
		t.Fatalf("the memo kept %d blocks, %d bytes, over its %d-byte limit", len(chromaMemo.spans), chromaMemo.size, chromaMemoLimit)
	}
}
