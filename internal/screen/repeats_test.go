package screen

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestRepeatedStepFoldsIntoOneLine(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	step := func(id, text string) p.Item {
		return p.Item{ID: p.ItemID(id), Turn: "turn", Kind: p.ItemTool, Text: text, State: p.ItemCompleted}
	}
	turn := func(running bool, items ...p.Item) view.State {
		s := detailState(items...)
		if running {
			s.ActiveTurns = map[p.TurnID]p.Turn{"turn": {ID: "turn", State: p.TurnRunning}}
		}
		return s
	}
	model := func() (*Model, func() []string) {
		m := New(Options{}, func(i p.Item, _ parts.Layout, _ theme.Theme) string { return i.Text })
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		return m, func() []string {
			var got []string
			for _, line := range m.printQueue {
				got = append(got, ansi.Strip(line))
			}
			return got
		}
	}
	checked, again, later := step("a", "Checked how it works"), step("b", "Checked how it works"), step("d", "Checked how it works")
	file := step("c", "Checked #1")
	thinking := p.Item{ID: "thinking", Turn: "turn", Kind: p.ItemThinking, State: p.ItemCompleted}

	m, history := model()
	m.Update(turn(true, checked))
	m.Update(turn(true, checked, thinking, again))
	if live := ansi.Strip(m.View().Content); strings.Count(live, "Checked how it works") != 1 ||
		!strings.Contains(live, "Checked how it works · 2 times") || len(m.printQueue) != 0 {
		t.Fatalf("a run that may still grow left the live view: %q\n%s", history(), live)
	}
	m.Update(turn(true, checked, thinking, again, file))
	if got := history(); !slices.Equal(got, []string{"Checked how it works · 2 times"}) {
		t.Fatalf("history after the run settled: %q", got)
	}
	m.Update(turn(false, checked, thinking, again, file, later))
	if got := history(); !slices.Equal(got, []string{"Checked how it works · 2 times", "Checked #1", "Checked how it works"}) {
		t.Fatalf("history after the turn: %q", got)
	}
	if !slices.Equal(m.visible(), []p.ItemID{"a", "c", "d"}) {
		t.Fatalf("a folded step can take the focus: %v", m.visible())
	}

	m, history = model()
	reply := p.Item{ID: "reply", Turn: "turn", Kind: p.ItemMessage, Role: p.RoleBiv, Text: "Done.", State: p.ItemCompleted}
	checking := checked
	checking.State = p.ItemRunning
	m.Update(turn(true, checking))
	m.Update(turn(true, checked, reply))
	reply.Superseded = true
	m.Update(turn(true, checked, reply, again))
	m.Update(turn(false, checked, reply, again))
	if got := history(); !slices.Equal(got, []string{"Checked how it works", "Done.", "Checked how it works"}) {
		t.Fatalf("a repeat of a printed step vanished: %q", got)
	}
	checkSeparateRows(t, m, checked, again)
}

func checkSeparateRows(t *testing.T, m *Model, first, last p.Item) {
	t.Helper()
	if got := m.visible(); !slices.Equal(got, []p.ItemID{first.ID, last.ID}) || m.focused() != last.ID {
		t.Fatalf("visible=%v focused=%v", got, m.focused())
	}
	press(m, tea.KeyUp, false)
	press(m, 'o', true)
	if d := m.detail; d == nil || d.item.ID != first.ID || len(d.members) != 0 {
		t.Fatalf("detail=%+v", d)
	}
}

func fileEdits(lang string) []p.Item {
	title, done := "Edit file", "Updated index.html"
	if lang == "ko" {
		title, done = "파일 수정", "index.html 수정 완료"
	}
	var edits []p.Item
	for k, size := range []string{"13.9 KB", "14.0 KB", "14.1 KB"} {
		edits = append(edits, p.Item{
			ID: p.ItemID([]string{"a", "b", "c"}[k]), Turn: "turn", Kind: p.ItemTool, State: p.ItemCompleted,
			Display: p.Display{Title: title, Done: done + " · " + size},
			Detail:  &p.ItemDetail{Paths: []string{"index.html"}, Output: size},
		})
	}
	return edits
}

func TestSameFileHistoryAndDetail(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.printing, m.headerPrinted = true, true
	edits := fileEdits("en")
	hidden := p.Item{ID: "thought", Turn: "turn", Kind: p.ItemThinking, State: p.ItemCompleted}
	rows := []p.Item{edits[0], hidden, edits[1], edits[2]}
	for k, suffix := range []string{"", " · 2 times", " · 3 times"} {
		m.Update(checkTurn(true, rows[:k+2]))
		want := edits[k].Display.Done + suffix
		live := ansi.Strip(m.View().Content)
		if strings.Count(live, "index.html") != 1 || !strings.Contains(live, want) || len(m.printQueue) != 0 ||
			!slices.Equal(m.visible(), []p.ItemID{edits[0].ID}) {
			t.Fatalf("history=%q visible=%v\n%s", m.printQueue, m.visible(), live)
		}
	}
	m.Update(checkTurn(false, rows))
	m.Update(checkTurn(false, rows))
	if len(m.printQueue) != 1 || ansi.Strip(m.printQueue[0]) != "  ✓ "+edits[2].Display.Done+" · 3 times" {
		t.Fatalf("history=%q", m.printQueue)
	}
	press(m, 'o', true)
	var want []string
	for k, i := range edits {
		if k > 0 {
			want = append(want, "")
		}
		want = append(want, items.Detail(i, m.frame)...)
	}
	if d := m.detail; d == nil || !slices.Equal(d.rows, want) {
		t.Fatalf("detail=%+v", d)
	}
}

func TestSameFileKeyBoundaries(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	for _, tc := range []struct {
		title, path, done string
		multiple, fold    bool
	}{
		{"Edit file", "other.html", "same", false, false},
		{"Create file", "index.html", "same", false, false},
		{"Edit file", "index.html", "different", true, false},
		{"Edit file", "index.html", "same", true, true},
		{"", "index.html", "different", false, false},
	} {
		m := New(Options{Workspace: t.TempDir()}, nil)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		a, b := fileEdits("en")[0], fileEdits("en")[1]
		a.Display.Done, b.Display.Done = "same", tc.done
		b.Display.Title, b.Detail.Paths[0] = tc.title, tc.path
		if tc.title == "" {
			a.Display.Title = ""
		}
		if tc.multiple {
			a.Detail.Paths = append(a.Detail.Paths, "extra")
			b.Detail.Paths = append(b.Detail.Paths, "extra")
		}
		m.Update(detailState(a, b))
		want := []p.ItemID{a.ID, b.ID}
		if tc.fold {
			want = want[:1]
		}
		if got := m.visible(); !slices.Equal(got, want) {
			t.Fatalf("%+v: visible=%v", tc, got)
		}
	}
}

func TestSeparatePrintedFileAndBrowserRows(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	for _, steps := range [][]p.Item{fileEdits("en")[:2], checkTrial(t, "en")[:2]} {
		m := New(Options{Workspace: t.TempDir()}, nil)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.printing, m.headerPrinted = true, true
		a, b := steps[0], steps[1]
		reply := p.Item{ID: "reply", Turn: a.Turn, Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemCompleted, Text: "Done."}
		m.Update(checkTurn(true, []p.Item{a, reply}))
		before := slices.Clone(m.printQueue)
		reply.Superseded = true
		rows := []p.Item{a, reply, b}
		m.Update(checkTurn(true, rows))
		m.Update(checkTurn(false, rows))
		if len(before) != 2 || len(m.printQueue) != 3 || !slices.Equal(before, m.printQueue[:2]) {
			t.Fatalf("before=%q history=%q", before, m.printQueue)
		}
		checkSeparateRows(t, m, a, b)
	}
}

func TestSameFileFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	dir := filepath.Join(t.TempDir(), "bookshop")
	for _, lang := range []string{"en", "ko"} {
		m := New(Options{Workspace: dir, Language: lang, Clock: func() time.Time { return time.Unix(0, 0).UTC() }, Zone: time.UTC}, nil)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(detailState(fileEdits(lang)...))
		checkGolden(t, "same-file-"+lang+"-80x24", ansi.Strip(m.View().Content))
	}
}

func kindRunSteps(tool, title string, paths ...string) []p.Item {
	steps := make([]p.Item, len(paths))
	for k, path := range paths {
		steps[k] = p.Item{ID: p.ItemID(fmt.Sprintf("%s-%d", tool, k)), Turn: "turn", Kind: p.ItemTool, State: p.ItemCompleted,
			Display: p.Display{Title: title, Done: title + " " + path}, Detail: &p.ItemDetail{Tool: tool, Paths: []string{path}}}
	}
	return steps
}

func kindRunIDs(steps []p.Item) []p.ItemID {
	var ids []p.ItemID
	for _, i := range steps {
		ids = append(ids, i.ID)
	}
	return ids
}

func kindRunModel(t *testing.T, steps ...p.Item) *Model {
	t.Helper()
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(detailState(steps...))
	return m
}

func TestKindRunFoldsOneKind(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	for _, tc := range []struct {
		name  string
		steps []p.Item
		count int
	}{
		{"identical", kindRunSteps("read_file", "Read file", "a.go", "a.go"), 0},
		{"files", kindRunSteps("read_file", "Read file", "a.go", "b.go", "a.go"), 2},
		{"folders", kindRunSteps("list_files", "Look through files", "src", "docs"), 2},
		{"find", kindRunSteps("find_files", "Look through files", "src", "docs"), 2},
		{"searches", kindRunSteps("search", "Look through files", "src", "docs", "src"), 3},
	} {
		m := kindRunModel(t, tc.steps...)
		head, members := tc.steps[0].ID, kindRunIDs(tc.steps[1:])
		r := runs(m)
		if got := m.visible(); !slices.Equal(got, []p.ItemID{head}) || !slices.Equal(r.tails[head], members) {
			t.Fatalf("%s: visible=%v tails=%v", tc.name, got, r.tails)
		}
		press(m, 'o', true)
		if d := m.detail; d == nil || d.item.ID != head || !slices.Equal(kindRunIDs(d.members), members) {
			t.Fatalf("%s: detail=%+v", tc.name, d)
		}
		kind := kindRunHead(m, head, r.tails[head])
		if (kind != "") != (tc.count > 0) || r.line(m, head) == "" {
			t.Fatalf("%s: kind head %q", tc.name, kind)
		}
		last := tc.steps[len(tc.steps)-1].Detail.Paths[0]
		if row := ansi.Strip(r.line(m, head)); tc.count > 0 && (strings.Contains(row, last) || !strings.Contains(row, strconv.Itoa(tc.count))) {
			t.Fatalf("%s: head row %q", tc.name, row)
		}
	}
}

func TestKindRunBreaks(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	reads := kindRunSteps("read_file", "Read file", "a.go", "b.go", "c.go", "d.go")
	failed, running, checked := reads[1], reads[1], reads[1]
	failed.ID, failed.State = "failed", p.ItemFailed
	running.ID, running.State = "running", p.ItemRunning
	checked.ID, checked.Display.Title = "checked", "Check file"
	search := kindRunSteps("search", "Look through files", "src")[0]
	typed := p.Item{ID: "typed", Turn: "turn", Kind: p.ItemMessage, Role: p.RoleUser, State: p.ItemCompleted, Text: "Also the footer."}
	answer := p.Item{ID: "answer", Turn: "turn", Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemCompleted, Text: "Done."}
	question := p.Item{ID: "question", Turn: "turn", Kind: p.ItemQuestion, State: p.ItemCompleted, Display: p.Display{Title: "Which page?", Done: "Home"}}
	for _, between := range []p.Item{failed, running, typed, answer, question, search, checked} {
		m := kindRunModel(t, reads[0], reads[1], between, reads[2], reads[3])
		r := runs(m)
		if got := m.visible(); !slices.Equal(got, []p.ItemID{reads[0].ID, between.ID, reads[2].ID}) ||
			!slices.Equal(r.tails[reads[0].ID], []p.ItemID{reads[1].ID}) || !slices.Equal(r.tails[reads[2].ID], []p.ItemID{reads[3].ID}) {
			t.Fatalf("%s: visible=%v tails=%v", between.ID, got, r.tails)
		}
	}
	next := slices.Clone(reads)
	next[2].Turn, next[3].Turn = "next", "next"
	m := kindRunModel(t, next...)
	if got, r := m.visible(), runs(m); !slices.Equal(got, []p.ItemID{reads[0].ID, reads[2].ID}) || !slices.Equal(r.tails[reads[2].ID], []p.ItemID{reads[3].ID}) {
		t.Fatalf("turn boundary: visible=%v tails=%v", got, r.tails)
	}
}

func TestKindRunPrintedHead(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.printing, m.headerPrinted = true, true
	reads := kindRunSteps("read_file", "Read file", "a.go", "b.go", "c.go")
	reply := p.Item{ID: "reply", Turn: "turn", Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemCompleted, Text: "Done."}
	m.Update(checkTurn(true, []p.Item{reads[0], reads[1], reply}))
	before := slices.Clone(m.printQueue)
	reply.Superseded = true
	rows := []p.Item{reads[0], reads[1], reply, reads[2]}
	m.Update(checkTurn(true, rows))
	m.Update(checkTurn(false, rows))
	if len(before) != 2 || len(m.printQueue) != 3 || !slices.Equal(before, m.printQueue[:2]) {
		t.Fatalf("before=%q history=%q", before, m.printQueue)
	}
	if got := m.visible(); !slices.Equal(got, []p.ItemID{reads[0].ID, reads[2].ID}) || !slices.Equal(runs(m).tails[reads[0].ID], []p.ItemID{reads[1].ID}) {
		t.Fatalf("visible=%v tails=%v", got, runs(m).tails)
	}
}

func TestKindRunLeavesOtherSteps(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	for _, steps := range [][]p.Item{
		kindRunSteps("run_command", "Run program", "a", "b"),
		kindRunSteps("edit_file", "Edit file", "a.go", "b.go"),
		kindRunSteps("write_file", "Make file", "a.go", "b.go"),
		kindRunSteps("read_file", "", "a.go", "b.go"),
	} {
		m := kindRunModel(t, steps...)
		if got := m.visible(); !slices.Equal(got, kindRunIDs(steps)) {
			t.Fatalf("%s %q: visible=%v", steps[0].Detail.Tool, steps[0].Display.Title, got)
		}
	}
}

func TestKindRunDetails(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	at := time.Date(2025, 1, 14, 12, 0, 0, 0, time.Local)
	c, calls := detailPeerWithTimes(t, nil, func(q p.ItemTimesParams) (p.ItemTimesResult, *p.Error) {
		var reply p.ItemTimesResult
		for k, id := range q.Items {
			reply.Times = append(reply.Times, p.ItemTime{Item: id, At: at.Add(time.Duration(k) * time.Second).UTC(), DurationMS: int64(k+1) * 250})
		}
		return reply, nil
	}, false)
	m := New(Options{Connection: c, Language: "en", Workspace: t.TempDir()}, nil)
	m.accounts.checked = true
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 36})
	steps := kindRunSteps("read_file", "Read file", "index.html", "style.css", "app.js")
	state := detailState(steps...)
	state.TurnThreads = map[p.TurnID]p.ThreadID{"turn": "fixture"}
	m.Update(state)
	cmd := press(m, 'o', true)
	if cmd == nil || m.detail == nil {
		t.Fatal("missing detail load")
	}
	m.Update(cmd())
	assertTimeRequests(t, calls, steps)
	got := append([]p.Item{m.detail.item}, m.detail.members...)
	if len(got) != len(steps) {
		t.Fatalf("got %d members, want %d", len(got), len(steps))
	}
	for k, want := range steps {
		if got[k].ID != want.ID || !reflect.DeepEqual(got[k].Detail, want.Detail) {
			t.Fatalf("member %d: got %s %+v, want %s %+v", k, got[k].ID, got[k].Detail, want.ID, want.Detail)
		}
	}
	checkGolden(t, "kind-run-details-en-80x36", ansi.Strip(m.View().Content))
}

func TestKindRunFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	dir := filepath.Join(t.TempDir(), "bookshop")
	again := kindRunSteps("read_file", "Read file", "notes.md", "notes.md")
	for k := range again {
		again[k].ID = p.ItemID(fmt.Sprintf("again-%d", k))
	}
	steps := slices.Concat(kindRunSteps("read_file", "Read file", "index.html", "style.css", "app.js"),
		kindRunSteps("list_files", "Look through files", "src", "docs"),
		kindRunSteps("search", "Look through files", "src", "docs"), again)
	for _, lang := range []string{"en", "ko"} {
		m := New(Options{Workspace: dir, Language: lang, Clock: func() time.Time { return time.Unix(0, 0).UTC() }, Zone: time.UTC}, nil)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(detailState(steps...))
		if got := m.visible(); len(got) != 4 {
			t.Fatalf("%s: visible=%v", lang, got)
		}
		rows := strings.Split(ansi.Strip(m.View().Content), "\n")
		for k, row := range rows {
			rows[k] = strings.TrimRight(row, " ")
		}
		checkGolden(t, "kind-run-"+lang+"-80x24", strings.Join(rows, "\n"))
	}
}
