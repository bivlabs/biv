package parts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func makeMentionItem(path string, folder bool, needle string) MentionItem {
	start, end := 0, 0
	if needle != "" {
		if idx := strings.Index(strings.ToLower(path), strings.ToLower(needle)); idx >= 0 {
			start, end = idx, idx+len(needle)
		}
	}
	return MentionItem{Path: path, Folder: folder, Start: start, End: end}
}

func sampleMentionItems() []MentionItem {
	return []MentionItem{
		makeMentionItem("bookshop/design/", true, "design"),
		makeMentionItem("bookshop/design-guide.md", false, "design"),
		makeMentionItem("docs/bookshop-hours-page/design-notes.md", false, "design"),
		makeMentionItem("internal/screen/parts/testdata/nested/sub/bookshop-design-guide.html", false, "design"),
	}
}

func sampleManyMentionItems() []MentionItem {
	return []MentionItem{
		makeMentionItem("bookshop/design/", true, "des"),
		makeMentionItem("bookshop/design/layouts/", true, "des"),
		makeMentionItem("bookshop/design-guide.md", false, "des"),
		makeMentionItem("docs/guides/design-system.md", false, "des"),
		makeMentionItem("pages/site/design-preview.html", false, "des"),
		makeMentionItem("internal/screen/parts/testdata/nested/sub/bookshop-design-guide.html", false, "des"),
		makeMentionItem("pages/images/design-sketch.svg", false, "des"),
		makeMentionItem("notes/meeting-design-review.md", false, "des"),
	}
}

func renderMentionDock(f Frame, next NextState, m MentionState, working bool, typed string) string {
	f.Full = true
	t := f.Theme
	var out []string
	if len(next.Items) > 0 {
		out = append(out, NextRows(f, next)...)
		if f.Size != Tiny {
			out = append(out, "")
		}
	}
	out = append(out, MentionRows(f, m, 6)...)
	if f.Size != Tiny {
		w := f.Width - 4
		inner := w - 4
		border := t.Accent
		if working {
			border = t.Border
		}
		line := t.Accent.Bold(true).Inherit(t.Band).Render("› ") + t.Ink.Inherit(t.Band).Render(fit(typed, max(1, inner-2)))
		out = append(out, Box(w, "", border, t.Band, []string{line})...)
	}
	out = append(out, MentionHint(f, m))
	return strings.Join(out, "\n")
}

func TestMentionAndClipboardCopyDerived(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			ml, cl := c.Mention, c.Clipboard

			for _, field := range []string{
				ml.Title, ml.FolderMark, ml.FileMark, ml.Loading, ml.TinyLoading,
				ml.EmptyQuery, ml.EmptyMatch, ml.TinyEmpty,
				ml.MoreAbove[0], ml.MoreBelow[0],
				ml.MoveHint, ml.PickHint, ml.CloseEsc, ml.TinyPickHint,
				cl.CopiedAnswer, cl.CopiedRequest, cl.CopyFailed,
			} {
				if field == "" {
					t.Fatalf("empty Mention/Clipboard label in %q", lang)
				}
				if strings.Contains(field, "엔진") || strings.Contains(field, "주인님") || strings.Contains(field, "비브") || strings.Contains(field, "?") {
					t.Errorf("forbidden term in %q label %q", lang, field)
				}
			}

			if ml.FolderMark == ml.FileMark {
				t.Errorf("FolderMark and FileMark must differ in %q", lang)
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			items := sampleMentionItems()

			rows := MentionRows(f, MentionState{Query: "design", Items: items, Selected: 0, Total: 4}, 6)
			txt := ansi.Strip(strings.Join(rows, "\n"))
			for _, want := range []string{ml.Title, ml.FolderMark, ml.FileMark, "[design]"} {
				if !strings.Contains(txt, want) {
					t.Errorf("mention rows missing %q:\n%s", want, txt)
				}
			}
			hint := ansi.Strip(MentionHint(f, MentionState{Query: "design", Items: items}))
			if !strings.Contains(hint, ml.PickHint) || !strings.Contains(hint, ml.CloseEsc) {
				t.Errorf("mention hint missing expected keys: %q", hint)
			}

			narrow := f
			narrow.Layout = Measure(64, 24)
			longItem := makeMentionItem("internal/screen/parts/testdata/very-deep/folder/bookshop-hours.html", false, "hours")
			longRows := MentionRows(narrow, MentionState{Query: "hours", Items: []MentionItem{longItem}, Total: 1}, 6)
			longTxt := ansi.Strip(strings.Join(longRows, "\n"))
			if !strings.Contains(longTxt, "…/") || !strings.Contains(longTxt, "bookshop-[hours].html") {
				t.Errorf("long path did not middle-cut with whole filename and match:\n%s", longTxt)
			}

			dirMatch := makeMentionItem("internal/screen/parts/bookshop/very-deep/sub/index.html", false, "bookshop")
			dirRows := MentionRows(narrow, MentionState{Query: "bookshop", Items: []MentionItem{dirMatch}, Total: 1}, 6)
			dirTxt := ansi.Strip(strings.Join(dirRows, "\n"))
			if !strings.Contains(dirTxt, "[bookshop]") || !strings.Contains(dirTxt, "index.html") {
				t.Errorf("dir-match long path lost match or filename:\n%s", dirTxt)
			}

			loadTxt := ansi.Strip(strings.Join(MentionRows(f, MentionState{Query: "des", Loading: true}, 6), "\n"))
			if !strings.Contains(loadTxt, ml.Loading) {
				t.Errorf("loading rows missing %q: %q", ml.Loading, loadTxt)
			}
			emptyTxt := ansi.Strip(strings.Join(MentionRows(f, MentionState{Query: "주차장"}, 6), "\n"))
			if !strings.Contains(emptyTxt, fmt.Sprintf(ml.EmptyMatch, "주차장")) {
				t.Errorf("empty match rows missing expected copy: %q", emptyTxt)
			}

			many := sampleManyMentionItems()
			st := MentionState{Query: "des", Items: many, Selected: 7, Top: 0, Total: 18}
			top, count := MentionVisible(f, st, 6)
			if count != 6 || st.Selected < top || st.Selected >= top+count {
				t.Errorf("MentionVisible(sel=7) = (%d, %d), want 6 rows containing 7", top, count)
			}
			manyTxt := ansi.Strip(strings.Join(MentionRows(f, st, 6), "\n"))
			if !strings.Contains(manyTxt, formatCount(ml.MoreBelow, 18-(top+count))) {
				t.Errorf("MentionRows missing remaining Total count:\n%s", manyTxt)
			}

			active := f
			active.ControlActive = true
			if got := ansi.Strip(MentionHint(active, MentionState{Query: "des", Items: items})); !strings.Contains(got, c.StopControl) {
				t.Errorf("active control MentionHint missing %q: %q", c.StopControl, got)
			}

			if got := ansi.Strip(CopiedAnswerLine(f)); !strings.Contains(got, cl.CopiedAnswer) {
				t.Errorf("CopiedAnswerLine mismatch: %q", got)
			}
			if got := ansi.Strip(CopiedRequestLine(f)); !strings.Contains(got, cl.CopiedRequest) {
				t.Errorf("CopiedRequestLine mismatch: %q", got)
			}
			if got := ansi.Strip(CopyFailedLine(f)); !strings.Contains(got, cl.CopyFailed) {
				t.Errorf("CopyFailedLine mismatch: %q", got)
			}

			tiny := f
			tiny.Layout = Measure(48, 12)
			for _, ts := range []MentionState{
				{Query: "design", Items: items, Selected: 0, Total: 4},
				{Query: "des", Loading: true},
				{Query: "none"},
			} {
				tr := MentionRows(tiny, ts, 6)
				if len(tr) != 1 || ansi.StringWidth(tr[0]) > 48 {
					t.Errorf("tiny MentionRows(%+v) = %q", ts, tr)
				}
				if th := MentionHint(tiny, ts); ansi.StringWidth(th) > 48 {
					t.Errorf("tiny MentionHint(%+v) overflow: %q", ts, th)
				}
			}
		})
	}
}

func TestMentionAndClipboardGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	_ = time.UTC

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			items := sampleMentionItems()
			many := sampleManyMentionItems()
			typed := "Check @design and update the hours"
			if lang == "ko" {
				typed = "@design 참고해서 영업시간 안내 다듬어 줘"
			}

			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("mention-matches-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					st := MentionState{Query: "design", Items: items, Selected: 1, Total: 4}
					out := ansi.Strip(renderMentionDock(f, NextState{}, st, false, typed))
					for i, row := range strings.Split(out, "\n") {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
						if strings.HasSuffix(row, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, row)
						}
					}
					checkPartsGolden(t, name, out)
				})
			}

			for _, w := range []int{64, 80} {
				name := fmt.Sprintf("mention-states-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					scrolled := MentionState{Query: "des", Items: many, Selected: 4, Top: 1, Total: 14}
					emptyQ := "parking"
					if lang == "ko" {
						emptyQ = "주차장"
					}
					nextSt := NextState{Items: sampleNextItems(lang)[:2]}
					blocks := []string{
						renderMentionDock(f, NextState{}, scrolled, false, "@des"),
						renderMentionDock(f, NextState{}, MentionState{Query: emptyQ}, false, "@"+emptyQ),
						renderMentionDock(f, NextState{}, MentionState{Query: "des", Loading: true}, false, "@des"),
						renderMentionDock(f, nextSt, MentionState{Query: "design", Items: items[:3], Selected: 0, Total: 3}, true, typed),
					}
					out := ansi.Strip(strings.Join(blocks, "\n\n"))
					for i, row := range strings.Split(out, "\n") {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
						if strings.HasSuffix(row, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, row)
						}
					}
					checkPartsGolden(t, name, out)
				})
			}

			t.Run("mention-tiny-"+lang, func(t *testing.T) {
				f := Frame{Layout: Measure(48, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				lines := []string{
					MentionRows(f, MentionState{Query: "design", Items: items, Selected: 0, Total: 4}, 6)[0],
					MentionRows(f, MentionState{Query: "design", Items: items, Selected: 3, Total: 4}, 6)[0],
					MentionRows(f, MentionState{Query: "des", Loading: true}, 6)[0],
					MentionRows(f, MentionState{Query: "none"}, 6)[0],
					MentionHint(f, MentionState{Query: "design", Items: items}),
				}
				out := ansi.Strip(strings.Join(lines, "\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 48 {
						t.Errorf("tiny row %d exceeds 48 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("tiny row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "mention-tiny-"+lang+"-48x12", out)
			})

			t.Run("clipboard-"+lang+"-80", func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				out := ansi.Strip(strings.Join([]string{
					CopiedAnswerLine(f),
					CopiedRequestLine(f),
					CopyFailedLine(f),
				}, "\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("clipboard row %d exceeds 80 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("clipboard row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "clipboard-"+lang+"-80", out)
			})
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, tc := range []struct {
			lang, mode string
			dark       bool
		}{
			{"ko", "dark", true},
			{"ko", "light", false},
			{"en", "dark", true},
			{"en", "light", false},
		} {
			name := fmt.Sprintf("mention-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				items := sampleMentionItems()
				typed := "Check @design and update the hours"
				if tc.lang == "ko" {
					typed = "@design 참고해서 영업시간 안내 다듬어 줘"
				}
				out := renderMentionDock(f, NextState{Items: sampleNextItems(tc.lang)[:1]}, MentionState{Query: "design", Items: items, Selected: 1, Total: 4}, true, typed)
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled output missing ANSI color sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
