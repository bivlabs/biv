package screen

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

type mentionRecorder struct {
	calls []p.ThreadPathsParams
	paths []p.ThreadPath
	reply func(p.ThreadPathsParams) (p.ThreadPathsResult, error)
}

func (r *mentionRecorder) ThreadPaths(_ context.Context, q p.ThreadPathsParams) (p.ThreadPathsResult, error) {
	r.calls = append(r.calls, q)
	if r.reply != nil {
		return r.reply(q)
	}
	return p.ThreadPathsResult{Paths: slices.Clone(r.paths)}, nil
}

func (r *mentionRecorder) queries() []string {
	var queries []string
	for _, q := range r.calls {
		queries = append(queries, q.Query)
	}
	return queries
}

func mentionScreen(t *testing.T) (*Model, *mentionRecorder, *composerPeer) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	m := New(Options{Thread: "thread", Language: "en", DraftDir: t.TempDir()}, nil)
	sent := &composerPeer{}
	m.peer = sent
	m.now = func() time.Time { return time.Unix(3600, 0).UTC() }
	r := &mentionRecorder{}
	slot[mentionSlot](m).peer = r
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m, r, sent
}

func mentionPress(m *Model, k tea.KeyPressMsg) tea.Cmd {
	_, cmd := m.Update(k)
	return cmd
}

func mentionKey(code rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code} }

func mentionReplies(cmd tea.Cmd) []mentionReply {
	if cmd == nil {
		return nil
	}
	var replies []mentionReply
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			replies = append(replies, mentionReplies(c)...)
		}
	case mentionReply:
		replies = append(replies, msg)
	}
	return replies
}

func mentionDeliver(m *Model, cmd tea.Cmd) {
	for _, r := range mentionReplies(cmd) {
		_, next := m.Update(r)
		mentionDeliver(m, next)
	}
}

func mentionType(m *Model, s string) {
	for _, r := range s {
		k := tea.KeyPressMsg{Code: r, Text: string(r)}
		if r == ' ' {
			k.Code = tea.KeySpace
		}
		mentionDeliver(m, mentionPress(m, k))
	}
}

func mentionOpen(m *Model) bool {
	_, open := mentionShown(m)
	return open
}

func mentionFiles(names ...string) []p.ThreadPath {
	var paths []p.ThreadPath
	for _, n := range names {
		paths = append(paths, p.ThreadPath{Path: n})
	}
	return paths
}

func TestMentionOpensOnlyOnAnAtWordInTheBox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*Model, *mentionRecorder)
		keys  func(*Model)
		after func(*testing.T, *Model)
		open  bool
		calls []string
	}{
		{name: "at the start", keys: func(m *Model) { mentionType(m, "@") }, open: true, calls: []string{""}},
		{name: "after a space", keys: func(m *Model) { mentionType(m, "see @do") }, open: true, calls: []string{"", "d", "do"}},
		{name: "after a line break", keys: func(m *Model) {
			mentionType(m, "one")
			mentionPress(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
			mentionType(m, "@x")
		}, open: true, calls: []string{"", "x"}},
		{name: "an address", keys: func(m *Model) { mentionType(m, "a@b.c") }},
		{name: "home folder", setup: func(m *Model, _ *mentionRecorder) { m.options.RedirectedFromHome = true },
			keys: func(m *Model) { mentionType(m, "@") }},
		{name: "under a question card", keys: func(m *Model) { mentionType(m, "@do") }, after: func(t *testing.T, m *Model) {
			q := p.Question{ID: "q", Turn: "t", AllowText: true, Display: p.Display{Title: "?"}}
			m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"t": {ID: "t", Thread: m.options.Thread}}, Questions: map[string]p.Question{q.ID: q}})
			if g := m.gates.front(); g == nil || g.q == nil {
				t.Fatal("the question card is not in front")
			}
		}, calls: []string{"", "d", "do"}},
		{name: "offline", keys: func(m *Model) { mentionType(m, "@do") }, after: func(_ *testing.T, m *Model) { m.link = lost },
			calls: []string{"", "d", "do"}},
		{name: "after method-not-found", setup: func(_ *Model, r *mentionRecorder) {
			r.reply = func(p.ThreadPathsParams) (p.ThreadPathsResult, error) {
				return p.ThreadPathsResult{}, &p.Error{Code: p.CodeMethodNotFound, Message: "x"}
			}
		}, keys: func(m *Model) { mentionType(m, "@do then @x") }, calls: []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r, _ := mentionScreen(t)
				r.paths = mentionFiles("docs.md")
				if tc.setup != nil {
					tc.setup(m, r)
				}
				tc.keys(m)
				if tc.after != nil {
					tc.after(t, m)
				}
				if got := mentionOpen(m); got != tc.open {
					t.Fatalf("open %v, want %v", got, tc.open)
				}
				if !slices.Equal(r.queries(), tc.calls) {
					t.Fatalf("questions %q, want %q", r.queries(), tc.calls)
				}
				for _, q := range r.calls {
					if q.Thread != "thread" || q.Limit != mentionLimit {
						t.Fatalf("question %+v", q)
					}
				}
			})
		})
	}
}

func TestMentionEnterSendsWhenNoListIsOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, sent := mentionScreen(t)
		mentionType(m, "mail a@b.c")
		mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyEnter)))
		if len(r.calls) != 0 || len(sent.start) != 1 || sent.start[0].Text != "mail a@b.c" {
			t.Fatalf("questions %d, sends %+v", len(r.calls), sent.start)
		}
	})
}

func TestMentionAsksOncePerQueryAndDropsLateReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := mentionScreen(t)
		r.reply = func(q p.ThreadPathsParams) (p.ThreadPathsResult, error) {
			return p.ThreadPathsResult{Paths: mentionFiles(q.Query + "-1.md")}, nil
		}
		var held []mentionReply
		for _, c := range "@ab" {
			held = append(held, mentionReplies(mentionPress(m, tea.KeyPressMsg{Code: c, Text: string(c)}))...)
		}
		held = append(held, mentionReplies(mentionPress(m, mentionKey(tea.KeyLeft)))...)
		if !slices.Equal(r.queries(), []string{"", "a", "ab"}) || len(held) != 3 {
			t.Fatalf("questions %q, replies %d", r.queries(), len(held))
		}
		s := slot[mentionSlot](m)
		if !mentionOpen(m) || !s.state.Loading || len(s.state.Items) != 0 {
			t.Fatalf("before any answer: %+v", s.state)
		}
		m.Update(held[1])
		if !s.state.Loading || len(s.state.Items) != 0 {
			t.Fatalf("a late answer was used: %+v", s.state)
		}
		m.Update(held[2])
		want := parts.MentionState{Query: "ab", Items: []parts.MentionItem{{Path: "ab-1.md", Start: 0, End: 2}}, Total: 1}
		if s.state.Query != want.Query || !slices.Equal(s.state.Items, want.Items) || s.state.Total != 1 || s.state.Loading {
			t.Fatalf("state %+v", s.state)
		}
		m.Update(held[0])
		if s.state.Query != "ab" || !slices.Equal(s.state.Items, want.Items) {
			t.Fatalf("an older answer replaced the list: %+v", s.state)
		}
	})
}

func TestMentionFailedQuestionShowsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := mentionScreen(t)
		r.reply = func(p.ThreadPathsParams) (p.ThreadPathsResult, error) {
			return p.ThreadPathsResult{}, errors.New("lost")
		}
		mentionType(m, "@do")
		if mentionOpen(m) || m.notice != "" || m.input.text != "@do" {
			t.Fatalf("open %v, notice %q, box %q", mentionOpen(m), m.notice, m.input.text)
		}
		r.reply = nil
		r.paths = mentionFiles("docs.md")
		mentionType(m, "c")
		if !mentionOpen(m) || len(r.calls) != 4 {
			t.Fatalf("typing on did not ask again: open %v, questions %q", mentionOpen(m), r.queries())
		}
	})
}

func TestMentionMarksWhereTheQueryAppears(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := mentionScreen(t)
		r.paths = []p.ThreadPath{{Path: "Docs/ReadMe.md"}, {Path: "src/main.go"}, {Path: "ÄRGER/r.txt", Dir: true}, {Path: "notes"}}
		mentionType(m, "@readme")
		got := slot[mentionSlot](m).state.Items
		want := []parts.MentionItem{{Path: "Docs/ReadMe.md", Start: 5, End: 11}, {Path: "src/main.go"}, {Path: "ÄRGER/r.txt", Folder: true}, {Path: "notes"}}
		if !slices.Equal(got, want) {
			t.Fatalf("items %+v", got)
		}
		for _, tc := range []struct {
			path, query string
			start, end  int
		}{{"ÄRGER/r.txt", "är", 0, 3}, {"a/Ärger", "rg", 4, 6}, {"docs", "", 0, 0}, {"docs", "x", 0, 0}} {
			if s, e := mentionMatch(tc.path, tc.query); s != tc.start || e != tc.end {
				t.Fatalf("%q in %q: %d %d", tc.query, tc.path, s, e)
			}
		}
	})
}

func TestMentionKeysWhileTheListIsOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, sent := mentionScreen(t)
		for i := range 10 {
			r.paths = append(r.paths, p.ThreadPath{Path: fmt.Sprintf("f%d.md", i)})
		}
		mentionType(m, "x @f")
		s := slot[mentionSlot](m)
		for range 7 {
			mentionPress(m, mentionKey(tea.KeyDown))
		}
		top, count := parts.MentionVisible(m.frame, s.state, mentionRows)
		if s.state.Selected != 7 || s.state.Top != top || top == 0 || s.state.Selected >= top+count {
			t.Fatalf("after Down: selected %d top %d, visible %d+%d", s.state.Selected, s.state.Top, top, count)
		}
		for range 9 {
			mentionPress(m, mentionKey(tea.KeyDown))
		}
		mentionPress(m, mentionKey(tea.KeyUp))
		if s.state.Selected != 8 || m.input.text != "x @f" || m.input.pos != 4 {
			t.Fatalf("after Up: selected %d, box %q at %d", s.state.Selected, m.input.text, m.input.pos)
		}
		calls := len(r.calls)
		mentionPress(m, mentionKey(tea.KeyEscape))
		if mentionOpen(m) || m.input.text != "x @f" {
			t.Fatalf("Esc: open %v, box %q", mentionOpen(m), m.input.text)
		}
		mentionPress(m, tea.KeyPressMsg{Code: tea.KeyEscape, IsRepeat: true})
		mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyLeft)))
		mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyRight)))
		if mentionOpen(m) || len(r.calls) != calls || m.input.text != "x @f" {
			t.Fatalf("the list came back before the word changed: open %v, questions %q", mentionOpen(m), r.queries())
		}
		mentionType(m, "1")
		if !mentionOpen(m) || len(r.calls) != calls+1 {
			t.Fatalf("a changed word did not open the list: questions %q", r.queries())
		}
		mentionPress(m, mentionKey(tea.KeyEscape))
		mentionPress(m, mentionKey(tea.KeyEscape))
		if m.input.text != "" || len(sent.start) != 0 {
			t.Fatalf("the second Esc: box %q, sends %d", m.input.text, len(sent.start))
		}

		twin, tr, _ := mentionScreen(t)
		tr.reply = func(p.ThreadPathsParams) (p.ThreadPathsResult, error) {
			return p.ThreadPathsResult{}, &p.Error{Code: p.CodeMethodNotFound}
		}
		mentionType(twin, "x @f1")
		mentionPress(twin, mentionKey(tea.KeyEscape))
		if twin.input.text != "" {
			t.Fatalf("Esc without a list: box %q", twin.input.text)
		}
	})
}

func TestMentionPickFillsTheBox(t *testing.T) {
	for _, key := range []rune{tea.KeyEnter, tea.KeyTab} {
		t.Run(fmt.Sprintf("file %d", key), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r, sent := mentionScreen(t)
				r.paths = mentionFiles("docs/readme.md", "read.go")
				mentionType(m, "look at @rea")
				mentionDeliver(m, mentionPress(m, mentionKey(key)))
				if want := "look at @docs/readme.md "; m.input.text != want || m.input.pos != len(want) || mentionOpen(m) {
					t.Fatalf("box %q at %d, open %v", m.input.text, m.input.pos, mentionOpen(m))
				}
				mentionPress(m, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
				if m.input.text != "look at @rea" || m.input.pos != len("look at @rea") {
					t.Fatalf("Ctrl+Z: box %q at %d", m.input.text, m.input.pos)
				}
				if len(sent.start) != 0 || len(sent.steer) != 0 {
					t.Fatalf("picking sent %d starts, %d steers", len(sent.start), len(sent.steer))
				}
			})
		})
	}
	t.Run("file before a space", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, r, _ := mentionScreen(t)
			r.paths = mentionFiles("a.md")
			mentionType(m, "@ please")
			for range len(" please") {
				mentionPress(m, mentionKey(tea.KeyLeft))
			}
			mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyEnter)))
			if m.input.text != "@a.md please" || m.input.pos != len("@a.md ") {
				t.Fatalf("box %q at %d", m.input.text, m.input.pos)
			}
		})
	})
	t.Run("folder", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, r, sent := mentionScreen(t)
			r.paths = []p.ThreadPath{{Path: "docs", Dir: true}}
			mentionType(m, "@do")
			r.paths = mentionFiles("docs/a.md")
			mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyTab)))
			if m.input.text != "@docs/" || m.input.pos != len("@docs/") {
				t.Fatalf("box %q at %d", m.input.text, m.input.pos)
			}
			last := r.calls[len(r.calls)-1]
			s := slot[mentionSlot](m)
			if last.Query != "docs/" || !mentionOpen(m) || s.state.Query != "docs/" || len(s.state.Items) != 1 {
				t.Fatalf("question %+v, open %v, state %+v", last, mentionOpen(m), s.state)
			}
			mentionPress(m, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
			if m.input.text != "@do" || len(sent.start) != 0 || len(sent.steer) != 0 {
				t.Fatalf("Ctrl+Z: box %q; sends %d", m.input.text, len(sent.start))
			}
		})
	})
}

func mentionWorking(t *testing.T) (*Model, *mentionRecorder, *composerPeer) {
	t.Helper()
	m, r, sent := mentionScreen(t)
	m.Update(runningTurn("t"))
	if m.activeTurn() == nil {
		t.Fatal("no running turn")
	}
	r.paths = mentionFiles("a.md", "b.md", "c.md")
	return m, r, sent
}

func mentionBottom(m *Model) []string {
	rows, _, _ := m.bottom(m.activeTurn(), m.frame, m.now())
	return rows
}

func TestMentionKeysWhileWorkRuns(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  rune
	}{{"enter picks", tea.KeyEnter}, {"tab picks", tea.KeyTab}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, _, sent := mentionWorking(t)
				mentionType(m, "fix @a")
				s := slot[mentionSlot](m)
				if !mentionOpen(m) || len(s.state.Items) != 3 {
					t.Fatalf("open %v, state %+v", mentionOpen(m), s.state)
				}
				mentionPress(m, mentionKey(tea.KeyDown))
				mentionPress(m, mentionKey(tea.KeyDown))
				mentionPress(m, mentionKey(tea.KeyUp))
				if s.state.Selected != 1 {
					t.Fatalf("selected %d", s.state.Selected)
				}
				mentionDeliver(m, mentionPress(m, mentionKey(tc.key)))
				if m.input.text != "fix @b.md " || mentionOpen(m) {
					t.Fatalf("box %q, open %v", m.input.text, mentionOpen(m))
				}
				if len(sent.steer) != 0 || len(sent.start) != 0 || len(savedTexts(m)) != 0 || m.gates.stop != "" {
					t.Fatalf("steers %d, starts %d, saved %q, stop %q", len(sent.steer), len(sent.start), savedTexts(m), m.gates.stop)
				}
			})
		})
	}
	t.Run("esc closes, the next esc asks to stop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _ := mentionWorking(t)
			mentionType(m, "fix @a")
			mentionPress(m, mentionKey(tea.KeyEscape))
			if mentionOpen(m) || m.gates.stop != "" || m.input.text != "fix @a" {
				t.Fatalf("first Esc: open %v, stop %q, box %q", mentionOpen(m), m.gates.stop, m.input.text)
			}
			mentionPress(m, mentionKey(tea.KeyEscape))
			if m.gates.stop != "t" || m.input.text != "fix @a" {
				t.Fatalf("second Esc: stop %q, box %q", m.gates.stop, m.input.text)
			}
			twin, _, _ := mentionWorking(t)
			mentionType(twin, "fix")
			mentionPress(twin, mentionKey(tea.KeyEscape))
			if twin.gates.stop != "t" {
				t.Fatalf("Esc without a list: stop %q", twin.gates.stop)
			}
		})
	})
	t.Run("closed list: enter steers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, sent := mentionWorking(t)
			mentionType(m, "fix @a")
			mentionPress(m, mentionKey(tea.KeyEscape))
			mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyEnter)))
			if len(sent.steer) != 1 || sent.steer[0].Text != "fix @a" || sent.steer[0].Turn != "t" {
				t.Fatalf("steers %+v", sent.steer)
			}
		})
	})
	t.Run("closed list: tab saves for next", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, sent := mentionWorking(t)
			mentionType(m, "fix @a")
			mentionPress(m, mentionKey(tea.KeyEscape))
			mentionDeliver(m, mentionPress(m, mentionKey(tea.KeyTab)))
			if !slices.Equal(savedTexts(m), []string{"fix @a"}) || m.input.text != "" || len(sent.steer) != 0 {
				t.Fatalf("saved %q, box %q, steers %d", savedTexts(m), m.input.text, len(sent.steer))
			}
		})
	})
}

func TestMentionHintGivesWayToTheSavedRequestHint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := mentionWorking(t)
		mentionType(m, "fix @a")
		box, _, _ := inputDock(m, m.frame, true)
		s := slot[mentionSlot](m).state
		if mentionAdjacent(mentionBottom(m), slices.Concat(box, []string{parts.MentionHint(m.frame, s)})) < 0 {
			t.Fatalf("the list's hint is not under the box: %q", mentionBottom(m))
		}
		mentionPress(m, mentionKey(tea.KeyEscape))
		box, _, _ = inputDock(m, m.frame, true)
		hint := nextHint(m, m.frame, true)
		if hint == "" || mentionAdjacent(mentionBottom(m), slices.Concat(box, []string{hint})) < 0 {
			t.Fatalf("the saved-request hint did not come back: %q", mentionBottom(m))
		}
	})
}

func mentionAdjacent(rows, want []string) int {
	for i := range rows {
		if slices.Equal(rows[i:min(len(rows), i+len(want))], want) {
			return i
		}
	}
	return -1
}

func TestMentionDrawsAboveTheBox(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := mentionScreen(t)
		r.paths = mentionFiles("a.md", "b.md")
		openList(m).items = []nextItem{{text: "saved one"}}
		bottom := func(m *Model) []string {
			rows, _, _ := m.bottom(m.activeTurn(), m.frame, m.now())
			return rows
		}
		box := func(m *Model) []string {
			rows, _, _ := inputDock(m, m.frame, false)
			return rows
		}
		closedDock := func(m *Model) []string {
			rows := slices.Concat(nextRows(m, m.frame), box(m))
			if hint := nextHint(m, m.frame, false); hint != "" {
				rows = append(rows, hint)
			}
			return rows
		}
		mentionType(m, "x")
		closed := closedDock(m)
		if mentionAdjacent(bottom(m), closed) < 0 {
			t.Fatalf("the dock changed with no list:\n%s\n--\n%s", ansi.Strip(strings.Join(bottom(m), "\n")), ansi.Strip(strings.Join(closed, "\n")))
		}

		mentionType(m, " @")
		s := slot[mentionSlot](m).state
		list := parts.MentionRows(m.frame, s, mentionRows)
		want := slices.Concat(nextRows(m, m.frame), []string{""}, list, box(m), []string{parts.MentionHint(m.frame, s)})
		if len(nextRows(m, m.frame)) == 0 || mentionAdjacent(bottom(m), want) < 0 {
			t.Fatalf("rows %q", bottom(m))
		}

		mentionPress(m, mentionKey(tea.KeyEscape))
		closed = closedDock(m)
		twin, tr, _ := mentionScreen(t)
		openList(twin).items = []nextItem{{text: "saved one"}}
		slot[mentionSlot](twin).missing = true
		mentionType(twin, "x @")
		if mentionAdjacent(bottom(m), closed) < 0 || !slices.Equal(bottom(m), bottom(twin)) || len(tr.calls) != 0 {
			t.Fatalf("closed rows %q, want %q", bottom(m), bottom(twin))
		}

		plain, pr, _ := mentionScreen(t)
		pr.paths = mentionFiles("a.md")
		mentionType(plain, "@")
		s = slot[mentionSlot](plain).state
		want = slices.Concat(parts.MentionRows(plain.frame, s, mentionRows), box(plain), []string{parts.MentionHint(plain.frame, s)})
		if at := mentionAdjacent(bottom(plain), want); at != 0 {
			t.Fatalf("without saved requests the list starts at %d: %q", at, bottom(plain))
		}
	})
}
