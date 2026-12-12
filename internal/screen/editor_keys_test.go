package screen

import (
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

var draftKeys = map[string]tea.KeyPressMsg{
	"up":            {Code: tea.KeyUp},
	"down":          {Code: tea.KeyDown},
	"home":          {Code: tea.KeyHome},
	"end":           {Code: tea.KeyEnd},
	"ctrl+a":        {Code: 'a', Mod: tea.ModCtrl},
	"ctrl+e":        {Code: 'e', Mod: tea.ModCtrl},
	"ctrl+w":        {Code: 'w', Mod: tea.ModCtrl},
	"alt+backspace": {Code: tea.KeyBackspace, Mod: tea.ModAlt},
	"ctrl+k":        {Code: 'k', Mod: tea.ModCtrl},
	"ctrl+u":        {Code: 'u', Mod: tea.ModCtrl},
	"delete":        {Code: tea.KeyDelete},
}

func TestDraftKeyNames(t *testing.T) {
	for name, k := range draftKeys {
		if k.String() != name {
			t.Errorf("%s arrives as %q", name, k.String())
		}
	}
}

func TestEditorRowsAndLineKeys(t *testing.T) {
	const coder = "👩‍💻"
	for _, c := range []struct {
		name, text string
		pos        int
		key        string
		width      int
		want       string
		wantPos    int
		ok         bool
		dy         int
	}{
		{"up keeps the column", "abcd\nefgh", 7, "up", 40, "abcd\nefgh", 2, true, -1},
		{"down keeps the column", "abcd\nefgh", 2, "down", 40, "abcd\nefgh", 7, true, 1},
		{"up on the first row", "abcd\nefgh", 2, "up", 40, "abcd\nefgh", 2, false, 0},
		{"down on the last row", "abcd\nefgh", 7, "down", 40, "abcd\nefgh", 7, false, 0},
		{"empty box", "", 0, "up", 40, "", 0, false, 0},
		{"short row ends the move", "abcdef\nxy", 5, "down", 40, "abcdef\nxy", 9, true, 1},
		{"into an empty line", "ab\n\ncd", 1, "down", 40, "ab\n\ncd", 3, true, 1},
		{"out of an empty line", "ab\n\ncd", 3, "down", 40, "ab\n\ncd", 4, true, 1},
		{"up a wrapped row", "abcdefgh", 6, "up", 4, "abcdefgh", 2, true, -1},
		{"down a wrapped row", "abcdefgh", 2, "down", 4, "abcdefgh", 6, true, 1},
		{"caret after a full last row", "abcdefgh", 8, "up", 4, "abcdefgh", 4, true, -1},
		{"Hangul counts two cells", "가나다라", 9, "up", 4, "가나다라", 3, true, -1},
		{"never inside a wide character", "a가b\n가가", 4, "down", 40, "a가b\n가가", 9, true, 1},
		{"joined emoji is one stop", coder + "x\nab", 14, "up", 40, coder + "x\nab", 0, true, -1},
		{"column after a joined emoji", coder + "x\nab", 11, "down", 40, coder + "x\nab", 15, true, 1},
		{"own row under a full row, up", "abcd\nef", 4, "up", 4, "abcd\nef", 0, true, -1},
		{"own row under a full row, down", "abcd\nef", 4, "down", 4, "abcd\nef", 5, true, 0},
		{"full row skips the own row", "abcd\nef", 2, "down", 4, "abcd\nef", 7, true, 1},
		{"home", "ab\ncd", 4, "home", 0, "ab\ncd", 3, true, 0},
		{"ctrl+a", "ab\ncd", 4, "ctrl+a", 0, "ab\ncd", 3, true, 0},
		{"end", "ab\ncd", 3, "end", 0, "ab\ncd", 5, true, 0},
		{"ctrl+e", "ab\ncd", 3, "ctrl+e", 0, "ab\ncd", 5, true, 0},
		{"ctrl+u keeps other lines", "ab\ncd" + coder + "e", 16, "ctrl+u", 0, "ab\ne", 3, true, 0},
		{"ctrl+u at a line start", "ab", 0, "ctrl+u", 0, "ab", 0, true, 0},
		{"ctrl+k keeps other lines", "ab\ncd" + coder + "e", 4, "ctrl+k", 0, "ab\nc", 4, true, 0},
		{"ctrl+k at a line end", "ab\ncd", 2, "ctrl+k", 0, "ab\ncd", 2, true, 0},
		{"ctrl+w skips spaces", "say hello  ", 11, "ctrl+w", 0, "say ", 4, true, 0},
		{"ctrl+w takes a joined emoji whole", "hi " + coder + coder, 25, "ctrl+w", 0, "hi ", 3, true, 0},
		{"ctrl+w at a line start", "ab\ncd", 3, "ctrl+w", 0, "cd", 0, true, 0},
		{"alt+backspace on Hangul", "안녕 하세요", 16, "alt+backspace", 0, "안녕 ", 7, true, 0},
		{"alt+backspace mid word", "안녕 하세요", 10, "alt+backspace", 0, "안녕 세요", 7, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := editor{text: c.text, pos: c.pos}
			before := e
			var ok bool
			if c.key == "up" || c.key == "down" {
				ok = e.move(c.key, c.width)
			} else {
				ok = e.edit(c.key)
			}
			if ok != c.ok || e.text != c.want || e.pos != c.wantPos {
				t.Fatalf("got %q at %d (%v), want %q at %d (%v)", e.text, e.pos, ok, c.want, c.wantPos, c.ok)
			}
			if c.width == 0 {
				return
			}
			_, _, y0 := before.layout(c.width)
			_, _, y1 := e.layout(c.width)
			if y1-y0 != c.dy {
				t.Fatalf("layout caret row moved from %d to %d, want a change of %d", y0, y1, c.dy)
			}
		})
	}
}

func keysThrough(t *testing.T, m *Model, read func() editor, steps []string, want []editor) {
	t.Helper()
	for i, key := range steps {
		m.Update(draftKeys[key])
		if got := read(); got.text != want[i].text || got.pos != want[i].pos {
			t.Fatalf("after %s: %q at %d, want %q at %d", key, got.text, got.pos, want[i].text, want[i].pos)
		}
	}
}

var lineSteps = []string{"up", "down", "ctrl+a", "ctrl+e", "home", "end", "ctrl+w", "alt+backspace", "ctrl+a", "ctrl+k"}

var lineWants = []editor{
	{text: "first line\nsecond", pos: 6}, {text: "first line\nsecond", pos: 17},
	{text: "first line\nsecond", pos: 11}, {text: "first line\nsecond", pos: 17},
	{text: "first line\nsecond", pos: 11}, {text: "first line\nsecond", pos: 17},
	{text: "first line\n", pos: 11}, {text: "first ", pos: 6},
	{text: "first ", pos: 0}, {text: "", pos: 0},
}

var clearSteps, clearWants = []string{"ctrl+a", "ctrl+k", "delete", "ctrl+k"}, []editor{
	{text: "first line\nsecond", pos: 0}, {text: "\nsecond", pos: 0}, {text: "second", pos: 0}, {text: "", pos: 0},
}

func TestDraftKeysInEveryBox(t *testing.T) {
	t.Run("message box", func(t *testing.T) {
		m, _ := composeScreen(t)
		m.Update(detailState(
			p.Item{ID: "a", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: "one"}},
			p.Item{ID: "b", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: "two"}}))
		m.Update(draftKeys["up"])
		if m.focused() != "a" {
			t.Fatalf("empty box: focus %q, want a", m.focused())
		}
		m.Update(tea.PasteMsg{Content: "first line\nsecond"})
		focus := m.focused()
		keysThrough(t, m, func() editor { return m.input }, lineSteps, lineWants)
		m.Update(tea.PasteMsg{Content: "first line\nsecond"})
		keysThrough(t, m, func() editor { return m.input }, []string{"up", "up"}, []editor{
			{text: "first line\nsecond", pos: 6}, {text: "first line\nsecond", pos: 6}})
		if m.focused() != focus {
			t.Fatalf("a key inside the draft moved the focus to %q", m.focused())
		}
		keysThrough(t, m, func() editor { return m.input }, clearSteps, clearWants)
		m.Update(tea.PasteMsg{Content: strings.Repeat("가", 40)})
		wrappedRowUp(t, m)
	})
	t.Run("card answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _, s := gateFixture(t, "en")
			s.Approvals = nil
			m.Update(s)
			m.View()
			m.Update(draftKeys["down"])
			m.Update(draftKeys["down"])
			g := m.gates.front()
			if !g.free() {
				t.Fatal("not on the card's own answer")
			}
			m.Update(draftKeys["up"])
			if g.selected != 1 {
				t.Fatalf("empty answer: choice %d, want 1", g.selected)
			}
			m.Update(draftKeys["down"])
			m.Update(tea.PasteMsg{Content: "first line\nsecond"})
			keysThrough(t, m, func() editor { return g.text }, lineSteps, lineWants)
			m.Update(tea.PasteMsg{Content: "first line\nsecond"})
			keysThrough(t, m, func() editor { return g.text }, []string{"up"}, []editor{{text: "first line\nsecond", pos: 6}})
			if g.selected != 2 {
				t.Fatalf("a move inside the answer chose %d", g.selected)
			}
			m.Update(draftKeys["up"])
			if g.selected != 1 || g.text.pos != 6 {
				t.Fatalf("first row: choice %d at %d, want choice 1", g.selected, g.text.pos)
			}
			m.Update(draftKeys["down"])
			keysThrough(t, m, func() editor { return g.text }, clearSteps, clearWants)
			m.Update(tea.PasteMsg{Content: strings.Repeat("가", 50)})
			wrappedRowUp(t, m)
		})
	})
	t.Run("list filter", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _ := historyFixture(t, "en")
			finishKey(t, m, 'r', true)
			m.Update(tea.PasteMsg{Content: "shop hours"})
			filter := func() editor { return m.list.filter }
			keysThrough(t, m, filter, []string{"ctrl+w", "alt+backspace"}, []editor{{text: "shop ", pos: 5}, {text: "", pos: 0}})
			m.Update(tea.PasteMsg{Content: "shop hours"})
			keysThrough(t, m, filter, []string{"ctrl+a", "ctrl+e", "home", "end", "ctrl+u"},
				[]editor{{text: "shop hours", pos: 0}, {text: "shop hours", pos: 10}, {text: "shop hours", pos: 0}, {text: "shop hours", pos: 10}, {text: "", pos: 0}})
			m.Update(tea.PasteMsg{Content: "shop hours"})
			keysThrough(t, m, filter, []string{"home", "ctrl+k"}, []editor{{text: "shop hours", pos: 0}, {text: "", pos: 0}})
			m.Update(tea.PasteMsg{Content: "s"})
			m.Update(draftKeys["down"])
			if m.list.selected != 1 {
				t.Fatalf("Down in a one-row filter chose %d, want the next conversation", m.list.selected)
			}
			m.Update(draftKeys["up"])
			if m.list.selected != 0 || m.list.filter.pos != 1 {
				t.Fatalf("Up in a one-row filter: row %d, caret %d", m.list.selected, m.list.filter.pos)
			}
		})
	})
}

func wrappedRowUp(t *testing.T, m *Model) {
	t.Helper()
	before := m.View().Cursor
	m.Update(draftKeys["up"])
	after := m.View().Cursor
	if before == nil || after == nil || after.X != before.X || after.Y != before.Y-1 {
		t.Fatalf("Up in a wrapped draft moved the cursor from %+v to %+v", before, after)
	}
}
