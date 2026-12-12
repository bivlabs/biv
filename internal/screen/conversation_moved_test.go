package screen

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

type movedPeerFake struct {
	*historyPeer
	offered bool
	asked   []p.ThreadMovedParams
	forks   []p.ThreadForkParams
	here    []p.Thread
}

func (c *movedPeerFake) ListThreads(ctx context.Context, q p.ThreadListParams) (p.ThreadListResult, error) {
	if q.Workspace == "" {
		return c.historyPeer.ListThreads(ctx, q)
	}
	return p.ThreadListResult{Threads: c.here}, nil
}

func (c *movedPeerFake) ThreadMovedAvailable() bool { return c.offered }

func (c *movedPeerFake) MovedThreads(_ context.Context, q p.ThreadMovedParams) (p.ThreadMovedResult, error) {
	c.asked = append(c.asked, q)
	return p.ThreadMovedResult{Threads: []p.Thread{c.rows[3]}}, nil
}

func (c *movedPeerFake) ForkThread(_ context.Context, q p.ThreadForkParams) (p.ThreadResult, error) {
	c.forks = append(c.forks, q)
	thread := p.Thread{ID: "continued", Workspace: q.Workspace, Turns: 1}
	c.history[thread.ID] = p.ThreadReadResult{Thread: thread}
	return p.ThreadResult{Thread: thread}, nil
}

func movedScreen(t *testing.T, offered bool) (*Model, *movedPeerFake) {
	t.Helper()
	m, c := historyFixture(t, "en")
	shop := c.rows[3]
	c.history[shop.ID] = p.ThreadReadResult{Thread: shop, Turns: []p.Turn{{ID: "turn-3", Thread: shop.ID, State: p.TurnCompleted}}}
	fake := &movedPeerFake{historyPeer: c, offered: offered}
	m.threads = fake
	if !slices.ContainsFunc(m.features, func(f feature) bool { return f.name == "moved" && f.synced != nil }) {
		t.Fatal("the moved feature does not ask on a synced state")
	}
	if cmd := movedAsk(m); cmd != nil {
		m.Update(cmd())
	}
	if movedAsk(m) != nil {
		t.Fatal("asked twice")
	}
	return m, fake
}

func movedSelect(t *testing.T, m *Model, thread p.ThreadID) {
	t.Helper()
	finishKey(t, m, 'r', true)
	for m.list.matches()[m.list.selected].ID != thread {
		if press(m, tea.KeyDown, false) != nil {
			t.Fatal("moving asked the engine")
		}
	}
}

func TestMovedRowContinuesHereAsACopy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := movedScreen(t, true)
		folder := m.folder
		if !slices.Equal(fake.asked, []p.ThreadMovedParams{{Workspace: folder}}) {
			t.Fatalf("asked %+v", fake.asked)
		}
		movedSelect(t, m, "hidden-3")
		rowLine := strings.TrimSpace(ansi.Strip(parts.MovedFolderRowLine(m.frame, "/work/shop")))
		if frame := ansi.Strip(m.View().Content); rowLine == "" || strings.Count(frame, rowLine) != 1 {
			t.Fatalf("the old folder is not under the moved row alone:\n%s", frame)
		}
		finishKey(t, m, tea.KeyEnter, false)
		if len(fake.forks) != 1 || fake.forks[0].RequestKey == "" {
			t.Fatalf("forks %+v", fake.forks)
		}
		got := fake.forks[0]
		got.RequestKey = ""
		if want := (p.ThreadForkParams{Thread: "hidden-3", AfterTurn: "turn-3", Workspace: folder}); got != want {
			t.Fatalf("fork %+v, want %+v", got, want)
		}
		if m.list != nil || m.options.Thread != "continued" || m.options.Workspace != folder {
			t.Fatalf("screen on %s in %s", m.options.Thread, m.options.Workspace)
		}
	})
}

func TestMovedRowNotPickedChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := movedScreen(t, true)
		movedSelect(t, m, "hidden-3")
		escape(m)
		movedSelect(t, m, "hidden-4")
		finishKey(t, m, tea.KeyEnter, false)
		if len(fake.forks) != 0 || len(fake.starts) != 0 || m.options.Thread != "hidden-4" {
			t.Fatalf("forks %+v, starts %+v, open %s", fake.forks, fake.starts, m.options.Thread)
		}
	})
}

func movedLaunch(t *testing.T, here []p.Thread, offered bool) (*Model, *movedPeerFake) {
	t.Helper()
	m, c := historyFixture(t, "en")
	fake := &movedPeerFake{historyPeer: c, offered: offered, here: here}
	for i := range here {
		here[i].Workspace = m.folder
		thread := here[i]
		c.history[thread.ID] = p.ThreadReadResult{Thread: thread, Turns: []p.Turn{{ID: "own", Thread: thread.ID, State: p.TurnCompleted}}}
	}
	m.threads = fake
	if err := selectConversation(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if cmd := movedAsk(m); cmd != nil {
		m.Update(cmd())
	}
	return m, fake
}

func TestMovedNoteOnlyInAFolderWithoutHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := movedLaunch(t, nil, true)
		want := parts.MovedFolderNote(m.frame, parts.MovedFolderState{Conversations: []parts.MovedConversation{{Title: "Shop hours", OldFolder: "/work/shop"}}})
		rows := movedNoteRows(m, m.frame.Width)
		if len(want) == 0 || len(rows) != len(want) || rows[0] != strings.TrimPrefix(want[0], "  ") {
			t.Fatalf("note rows %q, want %q", rows, want)
		}
		if frame := ansi.Strip(m.View().Content); !strings.Contains(frame, "Shop hours") {
			t.Fatalf("the start screen does not show the earlier conversation:\n%s", frame)
		}
		movedNoteClear(m)
		if movedNoteRows(m, m.frame.Width) != nil {
			t.Fatal("the note stayed after the header printed it")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		m, _ := movedLaunch(t, []p.Thread{{ID: "own", Turns: 1}}, true)
		if rows := movedNoteRows(m, m.frame.Width); rows != nil {
			t.Fatalf("a folder with its own history shows %q", rows)
		}
		finishKey(t, m, 'n', true)
		if m.options.Thread != "fresh" || len(m.history.Turns) != 0 {
			t.Fatalf("Ctrl+N opened %s with %d turns", m.options.Thread, len(m.history.Turns))
		}
		if rows := movedNoteRows(m, m.frame.Width); rows != nil {
			t.Fatalf("a new conversation in a folder with history shows %q", rows)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		m, _ := movedLaunch(t, nil, false)
		if rows := movedNoteRows(m, m.frame.Width); rows != nil {
			t.Fatalf("no moved conversations, yet %q", rows)
		}
	})
}

func TestMovedNotAskedWithoutTheFeature(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, fake := movedScreen(t, false)
		movedSelect(t, m, "hidden-3")
		finishKey(t, m, tea.KeyEnter, false)
		if len(fake.asked) != 0 || len(fake.forks) != 0 || m.options.Thread != "hidden-3" {
			t.Fatalf("asked %+v, forks %+v, open %s", fake.asked, fake.forks, m.options.Thread)
		}
	})
}
