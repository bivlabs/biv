package screen

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

func (c *historyPeer) ForkThread(context.Context, p.ThreadForkParams) (p.ThreadResult, error) {
	return p.ThreadResult{}, errors.New("unexpected fork")
}

type goBackPeer struct {
	historyPeer
	forks   []p.ThreadForkParams
	forkErr error
}

func (c *goBackPeer) ForkThread(_ context.Context, q p.ThreadForkParams) (p.ThreadResult, error) {
	c.forks = append(c.forks, q)
	if c.forkErr != nil {
		return p.ThreadResult{}, c.forkErr
	}
	return p.ThreadResult{Thread: p.Thread{ID: "fork", Workspace: "/work/shop"}}, nil
}

var goBackWords = []string{"make a menu", "add prices", "print it"}

func goBackTurns(owners ...p.ThreadID) []p.Turn {
	base := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	var turns []p.Turn
	for i, text := range goBackWords {
		id := p.TurnID(fmt.Sprint("t", i+1))
		owner := p.ThreadID("source")
		if i < len(owners) {
			owner = owners[i]
		}
		turns = append(turns, p.Turn{ID: id, Thread: owner, State: p.TurnCompleted, StartedAt: base.Add(time.Duration(i) * time.Minute), Items: []p.Item{
			{ID: p.ItemID(id + "-ask"), Turn: id, Kind: p.ItemMessage, Role: p.RoleUser, State: p.ItemCompleted, Text: text},
			{ID: p.ItemID(id + "-reply"), Turn: id, Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemCompleted, Text: "done"},
		}})
	}
	return turns
}

func goBackScreen(t *testing.T, turns []p.Turn) (*Model, *goBackPeer, *composerPeer) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Workspace: "/work/shop", Language: "en", DraftDir: t.TempDir()}, nil)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	c := &goBackPeer{historyPeer: historyPeer{history: map[p.ThreadID]p.ThreadReadResult{}}}
	c.history["fork"] = p.ThreadReadResult{Thread: p.Thread{ID: "fork", Workspace: "/work/shop"}, Turns: slices.Clone(turns[:min(1, len(turns))])}
	sender := &composerPeer{}
	m.threads, m.peer = c, sender
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	attachHistory(m, p.ThreadReadResult{Thread: p.Thread{ID: "source", Workspace: "/work/shop"}, Turns: turns})
	m.printing = true
	return m, c, sender
}

func runGoBack(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runGoBack(m, c)
		}
	case goBackReply, submitResult:
		_, next := m.Update(msg)
		runGoBack(m, next)
	}
}

func escape(m *Model) tea.Cmd { return press(m, tea.KeyEscape, false) }

func pickRow(t *testing.T, m *Model, row int) {
	t.Helper()
	escape(m)
	escape(m)
	if goBackState(m).card == nil {
		t.Fatal("card did not open")
	}
	for range row {
		press(m, tea.KeyDown, false)
	}
	pick := press(m, tea.KeyEnter, false)
	if pick == nil || press(m, tea.KeyEnter, false) != nil {
		t.Fatal("expected exactly one pick in flight")
	}
	runGoBack(m, pick)
}

func TestGoBackOpensOnlyOnASecondEscWhenIdle(t *testing.T) {
	t.Run("opens", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _ := goBackScreen(t, goBackTurns())
			escape(m)
			s := goBackState(m)
			if s.hint == "" || m.notice != s.hint || s.card != nil {
				t.Fatalf("first Esc: hint %q notice %q card %v", s.hint, m.notice, s.card)
			}
			hint := s.hint
			escape(m)
			if s.card == nil || s.card.state.Selected != 0 || m.notice == hint {
				t.Fatal("second Esc did not open the card on the retry row")
			}
			rows := s.card.state.Rows
			texts := []string{rows[1].Text, rows[2].Text, rows[3].Text}
			if len(rows) != 4 || !rows[0].Retry || rows[0].Text != "print it" || !slices.Equal(texts, []string{"print it", "add prices", "make a menu"}) {
				t.Fatalf("rows %+v", rows)
			}
			for _, r := range rows {
				if r.Images != 0 {
					t.Fatalf("picture count invented: %+v", r)
				}
			}
			state := s.card.state
			state.Now = m.now()
			want, _ := m.frame.GoBackCard(state, goBackHeight)
			if got := m.card(20); !slices.Equal(got, want) {
				t.Fatalf("card rows differ from the look:\n%q\n%q", got, want)
			}
		})
	})
	t.Run("other-key", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _ := goBackScreen(t, goBackTurns())
			s := goBackState(m)
			escape(m)
			press(m, tea.KeyF5, false)
			if s.hint != "" || m.notice != "" {
				t.Fatalf("another key kept the hint %q", m.notice)
			}
			escape(m)
			if s.card != nil || s.hint == "" {
				t.Fatal("Esc after another key opened the card")
			}
			typeKeys(m, "x")
			escape(m)
			if m.input.text != "" || m.action != draftCleared || s.card != nil || s.hint != "" {
				t.Fatalf("input %q action %q card %v hint %q", m.input.text, m.action, s.card, s.hint)
			}
		})
	})
	t.Run("running", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _ := goBackScreen(t, goBackTurns())
			m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"run": {ID: "run", Thread: "source", State: p.TurnRunning}},
				TurnThreads: map[p.TurnID]p.ThreadID{"run": "source"}})
			escape(m)
			if s := goBackState(m); m.gates.stop != "run" || s.hint != "" || s.card != nil {
				t.Fatalf("stop %q hint %q card %v", m.gates.stop, s.hint, s.card)
			}
		})
	})
	t.Run("draft", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _ := goBackScreen(t, goBackTurns())
			typeKeys(m, "keep")
			escape(m)
			if s := goBackState(m); m.input.text != "" || m.action != draftCleared || s.hint != "" || s.card != nil {
				t.Fatalf("input %q action %q hint %q", m.input.text, m.action, s.hint)
			}
		})
	})
	t.Run("no-request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, _ := goBackScreen(t, nil)
			escape(m)
			escape(m)
			if s := goBackState(m); m.action != draftCleared || s.hint != "" || s.card != nil {
				t.Fatalf("action %q hint %q card %v", m.action, s.hint, s.card)
			}
		})
	})
	t.Run("close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, c, _ := goBackScreen(t, goBackTurns())
			escape(m)
			escape(m)
			escape(m)
			s := goBackState(m)
			if s.card != nil || s.hint != "" {
				t.Fatalf("Esc on the card: card %v hint %q", s.card, s.hint)
			}
			escape(m)
			if s.card != nil || s.hint == "" || len(c.forks)+len(c.starts) != 0 {
				t.Fatal("closing armed the next Esc to open the card")
			}
		})
	})
}

func TestGoBackContinuesFromBeforeTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, sender := goBackScreen(t, goBackTurns())
		pickRow(t, m, 2)
		if len(c.forks) != 1 || c.forks[0].RequestKey == "" ||
			c.forks[0] != (p.ThreadForkParams{RequestKey: c.forks[0].RequestKey, Thread: "source", AfterTurn: "t1"}) {
			t.Fatalf("forks %+v", c.forks)
		}
		if len(c.starts) != 0 || !slices.Equal(c.read, []p.ThreadID{"fork"}) || len(c.exported)+len(c.blobs) != 0 ||
			len(sender.start)+len(sender.steer)+len(sender.chunks) != 0 {
			t.Fatalf("other calls: starts %v reads %v sends %v", c.starts, c.read, sender.start)
		}
		if m.options.Thread != "fork" || m.history.Thread.ID != "fork" || m.input.text != "add prices" || m.request != nil || goBackState(m).card != nil {
			t.Fatalf("thread %q input %q", m.options.Thread, m.input.text)
		}
		if _, ok := m.state.Items["t1-ask"]; !ok || len(m.state.Order) != 2 {
			t.Fatalf("continued conversation %v", m.state.Order)
		}
		if notice := m.frame.GoBackNotice(false); len(m.printQueue) < len(notice) || !slices.Equal(m.printQueue[len(m.printQueue)-len(notice):], notice) {
			t.Fatal("the files-stay line was not printed last")
		}
	})
}

func TestGoBackForksFromTheOwnerOfAnInheritedTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _ := goBackScreen(t, goBackTurns("parent"))
		pickRow(t, m, 2)
		if len(c.forks) != 1 || c.forks[0].Thread != "parent" || c.forks[0].AfterTurn != "t1" {
			t.Fatalf("forks %+v", c.forks)
		}
	})
}

func TestGoBackToTheFirstRequestStartsAfresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _ := goBackScreen(t, goBackTurns())
		pickRow(t, m, 3)
		if len(c.forks) != 0 || len(c.starts) != 1 || c.starts[0].RequestKey == "" || c.starts[0].Workspace != "/work/shop" {
			t.Fatalf("forks %v starts %+v", c.forks, c.starts)
		}
		if m.options.Thread != "fresh" || m.input.text != "make a menu" {
			t.Fatalf("thread %q input %q", m.options.Thread, m.input.text)
		}
	})
}

func TestGoBackRetrySendsTheWordsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, sender := goBackScreen(t, goBackTurns())
		pickRow(t, m, 0)
		if len(c.forks) != 1 || c.forks[0].Thread != "source" || c.forks[0].AfterTurn != "t2" {
			t.Fatalf("forks %+v", c.forks)
		}
		if len(sender.start) != 1 || sender.start[0].Text != "print it" || sender.start[0].Thread != "fork" ||
			len(sender.start[0].Attachments) != 0 || len(sender.steer) != 0 {
			t.Fatalf("sends %+v", sender.start)
		}
		if notice := m.frame.GoBackNotice(true); len(m.printQueue) < len(notice) || !slices.Equal(m.printQueue[len(m.printQueue)-len(notice):], notice) {
			t.Fatal("the retry line was not printed last")
		}
	})
}

func TestGoBackFailureKeepsTheConversationAndReusesTheKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, sender := goBackScreen(t, goBackTurns())
		c.forkErr = &p.Error{Code: p.CodeBiv, Message: "fixture", Data: &p.ErrorData{Kind: p.ErrConflict}}
		order := slices.Clone(m.state.Order)
		pickRow(t, m, 1)
		if m.options.Thread != "source" || m.history.Thread.ID != "source" || !slices.Equal(m.state.Order, order) ||
			m.input.text != "" || m.request != nil || goBackState(m).card != nil || m.notice == "" || len(sender.start) != 0 {
			t.Fatalf("thread %q input %q notice %q", m.options.Thread, m.input.text, m.notice)
		}
		c.forkErr = nil
		pickRow(t, m, 1)
		if len(c.forks) != 2 || c.forks[0] != c.forks[1] || m.options.Thread != "fork" || m.input.text != "print it" {
			t.Fatalf("forks %+v thread %q", c.forks, m.options.Thread)
		}
	})
}
