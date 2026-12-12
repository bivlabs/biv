package screen

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"golang.org/x/text/unicode/norm"
)

func findScreen(t *testing.T, s view.State) *Model {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Language: "en", DraftDir: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(s)
	return m
}

func findItem(id string, role p.Role, text string) p.Item {
	return p.Item{ID: p.ItemID(id), Turn: "t1", Kind: p.ItemMessage, Role: role, State: p.ItemCompleted, Text: text}
}

func findStep(id, title, done string) p.Item {
	return p.Item{ID: p.ItemID(id), Turn: "t1", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: title, Done: done}}
}

var findLong = strings.Repeat("filler words ", 30) + "needle" + strings.Repeat(" tail", 30)

func findConversation() view.State {
	return detailState(
		findItem("ask", p.RoleUser, "Make the Landing page brighter"),
		findItem("answer", p.RoleBiv, "Sure.\nI changed the landing PAGE colors."),
		findStep("edit", "Edited page.css", "Changed the landing page styles"),
		findItem("ask-ko", p.RoleUser, "랜딩 페이지 글자를 키워 주세요"),
		findItem("answer-ko", p.RoleBiv, norm.NFD.String("랜딩 페이지 글자를 키웠어요.")),
		findItem("street", p.RoleBiv, "Die Straße ist lang."),
		findItem("long", p.RoleBiv, findLong),
	)
}

func findQuery(m *Model, query string) {
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	for _, r := range query {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestFindMatchesTheConversation(t *testing.T) {
	m := findScreen(t, findConversation())
	press(m, 'f', true)
	v := slot[findView](m)
	if !v.open || openView(m) == nil {
		t.Fatal("Ctrl+F did not open the find view")
	}
	type hit struct{ who, words string }
	for _, tc := range []struct {
		query string
		want  []hit
	}{
		{"LANDING page", []hit{{"you", "Landing page"}, {"biv", "landing PAGE"}, {"step", "landing page"}}},
		{"랜딩 페이지", []hit{{"you", "랜딩 페이지"}, {"biv", norm.NFD.String("랜딩 페이지")}}},
		{"STRASSE", []hit{{"biv", "Straße"}}},
		{"needle", []hit{{"biv", "needle"}}},
		{"zebra", nil},
		{"   ", nil},
		{"", nil},
	} {
		findQuery(m, tc.query)
		if v.query.text != tc.query || len(v.matches) != len(tc.want) {
			t.Fatalf("%q: query %q, %d matches %+v", tc.query, v.query.text, len(v.matches), v.matches)
		}
		for k, w := range tc.want {
			got := v.matches[k]
			if got.Who != w.who || got.Text[got.Start:got.End] != w.words {
				t.Errorf("%q match %d: %s %q [%d:%d]", tc.query, k, got.Who, got.Text, got.Start, got.End)
			}
		}
	}
	findQuery(m, "needle")
	if got := v.matches[0]; got.Text != findLong || got.Start != strings.Index(findLong, "needle") || got.End != got.Start+len("needle") {
		t.Fatalf("long line: [%d:%d]", got.Start, got.End)
	}
}

func TestFindCapsTheMatches(t *testing.T) {
	var lines []string
	for k := range findLimit + 20 {
		lines = append(lines, fmt.Sprintf("line %d", k))
	}
	m := findScreen(t, detailState(findItem("many", p.RoleBiv, strings.Join(lines, "\n"))))
	press(m, 'f', true)
	findQuery(m, "line")
	if got := slot[findView](m).matches; len(got) != findLimit || got[findLimit-1].Text != lines[findLimit-1] {
		t.Fatalf("%d matches", len(got))
	}
}

func TestFindSelectionMovesAndStaysVisible(t *testing.T) {
	var list []p.Item
	for k := range 40 {
		list = append(list, findItem(fmt.Sprintf("m%02d", k), p.RoleBiv, fmt.Sprintf("match number %d", k)))
	}
	m := findScreen(t, detailState(list...))
	press(m, 'f', true)
	v := slot[findView](m)
	findQuery(m, "match")
	visible := func() (top, count int) {
		return parts.FindVisible(findFrameOf(m), findState(m, v), exitNotice(m))
	}
	for range 30 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	top, count := visible()
	if len(v.matches) != 40 || v.selected != 30 || v.top != top || top == 0 || v.selected >= top+count {
		t.Fatalf("selected %d top %d, visible from %d count %d", v.selected, v.top, top, count)
	}
	m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
	if v.query.text != "match " || len(v.matches) != 40 || v.selected != 0 || v.top != 0 {
		t.Fatalf("typing kept selected %d top %d", v.selected, v.top)
	}
	for range 100 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if top, count = visible(); v.selected != 39 || v.top != top || v.selected >= top+count {
		t.Fatalf("selected %d top %d", v.selected, v.top)
	}
	for range 100 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	}
	if v.selected != 0 || v.top != 0 {
		t.Fatalf("selected %d top %d", v.selected, v.top)
	}
}

func TestFindEnterFocusesAndEscRestores(t *testing.T) {
	m := findScreen(t, findConversation())
	m.focus, m.scroll = "answer", 1
	press(m, 'f', true)
	v := slot[findView](m)
	findQuery(m, "landing")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if v.open || openView(m) != nil || m.focus != "answer" || m.scroll != 1 {
		t.Fatalf("Esc: open %v focus %q scroll %d", v.open, m.focus, m.scroll)
	}

	press(m, 'f', true)
	findQuery(m, "zebra")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !v.open || m.focus != "answer" {
		t.Fatalf("Enter without a match: open %v focus %q", v.open, m.focus)
	}
	findQuery(m, "STRASSE")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if v.open || m.focus != "street" || m.scroll != 0 || !strings.Contains(m.View().Content, "Die Straße ist lang.") {
		t.Fatalf("Enter: open %v focus %q scroll %d", v.open, m.focus, m.scroll)
	}
}

func TestFindEnterOnAFoldedStepFocusesItsRow(t *testing.T) {
	m := findScreen(t, detailState(findStep("a", "Checked how it works", ""), findStep("b", "Checked how it works", "")))
	if !runs(m).folded["b"] {
		t.Fatal("the fixture does not fold")
	}
	press(m, 'f', true)
	findQuery(m, "checked")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.focus != "a" {
		t.Fatalf("focus %q", m.focus)
	}
}

func TestFindOpensOnlyFromTheConversation(t *testing.T) {
	m := findScreen(t, findConversation())
	press(m, 'f', true)
	v := slot[findView](m)
	findQuery(m, "landing")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	press(m, 'f', true)
	if !v.open || v.query.text != "landing" || v.selected != 1 || len(v.matches) != 3 {
		t.Fatalf("a second Ctrl+F: open %v query %q selected %d", v.open, v.query.text, v.selected)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	press(m, 'o', true)
	press(m, 'f', true)
	if m.detail == nil || v.open {
		t.Fatalf("Ctrl+F over the details view: detail %v find %v", m.detail != nil, v.open)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	gate := findConversation()
	gate.Approvals = map[string]p.Approval{"a": {Display: p.Display{Title: "Allow?"}}}
	m.Update(gate)
	press(m, 'f', true)
	if m.gates.front() == nil || v.open {
		t.Fatalf("Ctrl+F over an approval card opened the view")
	}

	other := findScreen(t, findConversation())
	other.features = withFeature(other.features, feature{name: "card", cardOpen: func(*Model) bool { return true }})
	press(other, 'f', true)
	if slot[findView](other).open {
		t.Fatal("Ctrl+F over a card opened the view")
	}
}

func TestFindFrameIsTheLook(t *testing.T) {
	m := findScreen(t, findConversation())
	press(m, 'f', true)
	v := slot[findView](m)
	findQuery(m, "landing")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.exit.armed = true
	f := m.frame
	f.Full = true
	s := parts.FindState{Query: "landing", Caret: len("landing"), Matches: v.matches, Selected: 1, Now: m.now()}
	row := exitNotice(m)
	want := parts.FindFrame(f, m.options.Workspace, m.options.RedirectedFromHome, s, row)
	x, y := parts.FindQueryCursor(f, s)
	got := m.View()
	if row == "" || !got.AltScreen || got.Content != want || got.Cursor == nil || got.Cursor.X != x || got.Cursor.Y != y {
		t.Fatalf("frame differs from the look (cursor %+v, want %d,%d)\n%s\n---\n%s", got.Cursor, x, y, got.Content, want)
	}
}

func TestFindMatchTimes(t *testing.T) {
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	s := findConversation()
	s.ActiveTurns = map[p.TurnID]p.Turn{"t1": {ID: "t1", Thread: "thread", State: p.TurnRunning, StartedAt: start}}
	m := findScreen(t, s)
	press(m, 'f', true)
	v := slot[findView](m)
	findQuery(m, "landing")
	if v.matches[0].At != start {
		t.Fatalf("turn time: %v", v.matches[0].At)
	}
	asked := &findTimesRequest{cancel: func() {}}
	v.asking = asked
	recorded := start.Add(time.Minute)
	m.Update(findTimes{owner: &findTimesRequest{cancel: func() {}}, times: map[p.ItemID]time.Time{"ask": start.Add(time.Hour)}})
	m.Update(findTimes{owner: asked, times: map[p.ItemID]time.Time{"ask": recorded}})
	if v.matches[0].At != recorded || v.matches[1].At != start || v.asking != nil {
		t.Fatalf("recorded times: %v %v", v.matches[0].At, v.matches[1].At)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	s.Order = append([]p.ItemID{"new"}, s.Order...)
	s.Items["new"] = findItem("new", p.RoleBiv, "landing again")
	m.Update(s)
	if len(v.matches) != 4 || v.selected != 2 || v.matches[v.selected].Text != "I changed the landing PAGE colors." || v.matches[1].At != recorded {
		t.Fatalf("after new state: selected %d of %d", v.selected, len(v.matches))
	}
}
