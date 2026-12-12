package items_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func plain(i p.Item, width int) string {
	r := items.Renderer{Evidence: parts.Words("en").Evidence}
	return ansi.Strip(r.Render(i, parts.Measure(width, 24), theme.Resolve(colorprofile.ASCII, true)))
}

func TestRenameDetailsDrawNoEditChange(t *testing.T) {
	f := parts.Frame{Layout: parts.Measure(80, 24), Theme: theme.Resolve(colorprofile.ASCII, true), Copy: parts.Words("en")}
	without := func(i p.Item) p.Item {
		d := *i.Detail
		d.Edit = nil
		i.Detail = &d
		return i
	}
	files := []string{"api/user.go", "cmd/main.go"}
	rename := p.Item{Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: "Rename", Done: "Renamed fetchUser → loadUser (2 files)"},
		Detail: &p.ItemDetail{Tool: "rename_symbol", Paths: files, Edit: &p.EditDetail{Old: "fetchUser", New: "loadUser"}, Output: `{"state":"renamed"}`}}
	rows := items.Detail(rename, f)
	if !slices.Equal(rows, items.Detail(without(rename), f)) {
		t.Fatalf("a rename's names drew an edit change:\n%s", strings.Join(rows, "\n"))
	}
	for _, file := range files {
		if !strings.Contains(ansi.Strip(strings.Join(rows, "\n")), file) {
			t.Errorf("details miss renamed file %s", file)
		}
	}
	edit := p.Item{Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Done: "a.go updated"},
		Detail: &p.ItemDetail{Tool: "edit_file", Paths: []string{"a.go"}, Edit: &p.EditDetail{Old: "x := 1\n", New: "x := 2\n"}}}
	if slices.Equal(items.Detail(edit, f), items.Detail(without(edit), f)) {
		t.Fatal("a file edit no longer draws its change")
	}
}

func TestResultCardSaysHowToOpenItsResult(t *testing.T) {
	card := p.Item{Kind: p.ItemEvidence, State: p.ItemCompleted, Display: p.Display{Title: "Checks"}, Open: &p.ItemOpen{Kind: "page"},
		Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{Files: []string{"index.html"}, Lines: []p.EvidenceLine{{Mark: "checked", Text: "Page opens"}}}}}
	render := func(open bool, i p.Item) string {
		r := items.Renderer{Evidence: parts.Words("en").Evidence, Open: open}
		return ansi.Strip(r.Render(i, parts.Measure(80, 24), theme.Resolve(colorprofile.ASCII, true)))
	}
	words := parts.Words("en").Evidence
	if got := render(true, card); !strings.Contains(got, "["+words.Open+"]  "+words.Details) {
		t.Fatalf("an openable card hides how to open it:\n%s", got)
	}
	closed := card
	closed.Open = nil
	for _, got := range []string{render(false, card), render(true, closed)} {
		if strings.Contains(got, "Ctrl+P") || !strings.Contains(got, "Ctrl+O Details") {
			t.Fatalf("a card offers what this screen cannot open:\n%s", got)
		}
	}
}

func TestRecheckedReplyFoldsThenLeaves(t *testing.T) {
	folded := p.Item{Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemRunning, Superseded: true,
		Text: "First answer.\n\nIt had two paragraphs.", Display: p.Display{Title: "Earlier note", Doing: "Earlier note folded · rechecking"}}
	if got := plain(folded, 80); got != "  · Earlier note folded · rechecking" || items.Hidden(folded) {
		t.Fatalf("a reply being rechecked: %q hidden=%v", got, items.Hidden(folded))
	}
	replaced := folded
	replaced.State = p.ItemCompleted
	if got := plain(replaced, 80); got != "" || !items.Hidden(replaced) {
		t.Fatalf("a replaced reply still shows: %q hidden=%v", got, items.Hidden(replaced))
	}
}

func TestWideEvidenceLabelFitsWithItsResult(t *testing.T) {
	i := p.Item{Kind: p.ItemEvidence, Display: p.Display{Title: "Checks"},
		Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{Lines: []p.EvidenceLine{{Mark: "unchecked", Text: strings.Repeat("한", 80)}}}}}
	for _, lang := range []string{"en", "ko"} {
		r := items.Renderer{Evidence: parts.Words(lang).Evidence}
		for _, width := range []int{68, 80, 119, 120, 140} {
			l := parts.Measure(width, 24)
			rows := strings.Split(ansi.Strip(r.Render(i, l, theme.Resolve(colorprofile.ASCII, true))), "\n")
			if len(rows) < 2 || rows[0] != "  ○ Checks" {
				t.Fatalf("unexpected header: %q", rows)
			}
			if width < 120 {
				if !strings.HasPrefix(rows[1], "    ○ 한") {
					t.Fatalf("unexpected label at %d: %q", width, rows[1])
				}
				continue
			}
			prefix := "    ○ Not checked  "
			if lang == "ko" {
				prefix = "    ○ 미확인  "
			}
			if len(rows) != 2 || !strings.HasPrefix(rows[1], prefix) || !strings.HasSuffix(rows[1], "…") ||
				ansi.StringWidth(rows[1]) != 2+l.Block || !utf8.ValidString(rows[1]) {
				t.Fatalf("%s at %d: %q", lang, width, rows)
			}
		}
	}
}

func TestEvidenceDoesNotInheritItemOutcome(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	lines := []p.EvidenceLine{{Mark: "checked", Text: "Page opens"}, {Mark: "unchecked", Text: "Map offline"}, {Mark: "failed", Text: "Broken link"}}
	for _, tc := range []struct {
		count int
		state p.ItemState
		want  string
	}{
		{0, p.ItemRunning, "  ✓ Checks"},
		{1, p.ItemFailed, "  ✓ Checks\n    ✓ Page opens\n\n  ✗ Checks Check what changed."},
		{2, p.ItemCompleted, "  ○ Checks\n    ✓ Page opens\n    ○ Map offline"},
		{3, p.ItemCompleted, "  ✗ Checks\n    ✓ Page opens\n    ○ Map offline\n    ✗ Broken link"},
	} {
		item := p.Item{Kind: p.ItemEvidence, State: tc.state, Display: p.Display{Title: "Checks"},
			Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{Lines: lines[:tc.count]}}}
		if got := plain(item, 80); got != tc.want {
			t.Errorf("%s, %d results:\n%s", tc.state, tc.count, got)
		}
	}
}

func TestFoldedLabelsStayWithinCellContract(t *testing.T) {
	long := strings.Repeat("한", 68) + "\n다음 줄"
	for _, tc := range []struct {
		state p.ItemState
		next  string
		mark  string
		cap   int
	}{
		{p.ItemRunning, "", "◌", 60}, {p.ItemCompleted, "", "✓", 60},
		{p.ItemFailed, "", "·", 60},
		{p.ItemFailed, "Check what changed", "✗", 48}, {p.ItemResultUnknown, "", "?", 48},
	} {
		i := p.Item{Kind: p.ItemTool, State: tc.state, Display: p.Display{Title: long, Doing: long, Done: long, Next: tc.next},
			ID: "private-id", Text: "hidden", Detail: &p.ItemDetail{Command: "hidden", Output: "hidden"}}
		for _, width := range []int{60, 80, 120} {
			got := plain(i, width)
			prefix := "  " + tc.mark + " "
			if tc.mark == "✗" || tc.mark == "?" {
				spaced := strings.HasPrefix(got, "\n")
				got = strings.TrimPrefix(got, "\n")
				if !spaced || !strings.HasPrefix(got, prefix) || !strings.Contains(got, "Check what changed") || strings.ContainsAny(got, "\n") || strings.Contains(got, "hidden") || strings.Contains(got, "private-id") || ansi.StringWidth(got) > width || !utf8.ValidString(got) {
					t.Errorf("%s at %d columns: %q", tc.state, width, got)
				}
				continue
			}
			if !strings.HasPrefix(got, prefix) || !strings.HasSuffix(got, "…") ||
				strings.ContainsAny(got, "\nabcdefghijklmnopqrstuvwxyz") || !utf8.ValidString(got) ||
				ansi.StringWidth(got) != min(width, tc.cap+4) {
				t.Errorf("%s at %d columns: %q", tc.state, width, got)
			}
		}
	}
}

func TestWrappedDisplayPreservesWordsAndNeutralizesControls(t *testing.T) {
	words := strings.Repeat("바", 85) + " 끝"
	i := p.Item{Kind: p.ItemQuestion, State: p.ItemRunning,
		Display: p.Display{Title: "질문", Doing: words, Summary: "\x1b[31m요약\x1b[0m " + words}}
	got := plain(i, 60)
	if !strings.HasPrefix(got, "  ? 질문\n") || strings.Count(got, "…") != 2 || strings.Contains(got, "끝") || !strings.Contains(got, "요약") {
		t.Fatalf("missing waiting copy:\n%s", got)
	}
	for _, row := range strings.Split(got, "\n") {
		if ansi.StringWidth(row) > 60 {
			t.Fatalf("overflow: %q", row)
		}
	}
	i.Kind, i.State = "unrecognized", p.ItemCompleted
	i.Text, i.Detail = "hidden", &p.ItemDetail{Output: "hidden"}
	got = plain(i, 60)
	if !strings.HasPrefix(got, "  · 질문\n") || strings.Contains(got, "hidden") || !strings.HasSuffix(got, "…") || strings.Count(got, "\n") != 3 {
		t.Fatalf("unknown item must use Title and Summary: %q", got)
	}
}

func TestTurnThatChangedFilesEndsInAResultCard(t *testing.T) {
	made := func(lines ...p.EvidenceLine) p.Item {
		return p.Item{Kind: p.ItemEvidence, State: p.ItemCompleted, Display: p.Display{Title: "Checks"},
			Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{Files: []string{"site/index.html", "site/app.css"}, Lines: lines}}}
	}
	rows := strings.Split(plain(made(p.EvidenceLine{Mark: "checked", Text: "Page opens"}, p.EvidenceLine{Mark: "unchecked", Text: "Map offline"}), 80), "\n")
	if len(rows) != 7 || rows[0] != "" || !strings.HasPrefix(rows[1], "  ╭─ Built ─") || !strings.HasSuffix(rows[1], " index.html ─╮") ||
		!strings.HasPrefix(rows[2], "  ▌ ✓ Page opens") || !strings.HasPrefix(rows[3], "  ▌ ○ Map offline") ||
		!strings.Contains(rows[5], "Ctrl+O Details") || !strings.HasPrefix(rows[6], "  ╰") {
		t.Fatalf("result card:\n%s", strings.Join(rows, "\n"))
	}
	for _, row := range rows[1:] {
		if ansi.StringWidth(row) != ansi.StringWidth(rows[1]) || ansi.StringWidth(row) > 80 {
			t.Errorf("uneven card row: %q", row)
		}
	}
	if bad := plain(made(p.EvidenceLine{Mark: "failed", Text: "Broken link"}), 80); !strings.Contains(bad, "╭─ Something still needs fixing ─") {
		t.Errorf("a failed check kept the finished title:\n%s", bad)
	}
	if done := plain(made(p.EvidenceLine{Mark: "checked", Text: "Page opens"}), 80); !strings.Contains(done, "╭─ Done ─") {
		t.Errorf("a turn whose checks all passed is not done:\n%s", done)
	}
}

func TestMemberDetailWarnsOnMissedKeyboardTry(t *testing.T) {
	f := parts.Frame{Layout: parts.Measure(80, 24), Copy: parts.Words("en"), Theme: theme.Resolve(colorprofile.TrueColor, true)}
	step := func(check p.CheckDetail) string {
		i := p.Item{Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Done: "step"},
			Detail: &p.ItemDetail{Tool: "browser_act", Check: &check}}
		return items.MemberDetail(i, f, p.ItemTime{}, false)[0]
	}
	passed, missed := step(p.CheckDetail{Kind: "keyboard"}), step(p.CheckDetail{Kind: "keyboard", Missed: true})
	if errors := 1; missed != step(p.CheckDetail{Kind: "keyboard", Errors: &errors}) || missed == passed {
		t.Fatalf("missed %q passed %q", missed, passed)
	}
}
