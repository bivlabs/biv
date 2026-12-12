package screen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

type nextPeer struct {
	composerPeer
	fail []error
}

func (c *nextPeer) StartTurn(ctx context.Context, q p.TurnStartParams) (p.TurnResult, error) {
	r, _ := c.composerPeer.StartTurn(ctx, q)
	if len(c.fail) == 0 {
		return r, nil
	}
	err := c.fail[0]
	c.fail = c.fail[1:]
	return r, err
}

func nextScreen(t *testing.T, dir string, peer turnPeer) *Model {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	m := New(Options{Thread: "thread", DraftDir: dir}, nil)
	m.peer = peer
	m.now = func() time.Time { return time.Unix(3600, 0).UTC() }
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func deliver(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			deliver(m, c)
		}
	case nextReply, submitResult:
		_, next := m.Update(msg)
		deliver(m, next)
	}
}

func update(m *Model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	deliver(m, cmd)
}

func runningTurn(id p.TurnID) view.State {
	return view.State{ActiveTurns: map[p.TurnID]p.Turn{id: {ID: id, Thread: "thread"}}}
}

func endedTurn(id p.TurnID, state p.TurnState) view.State {
	var s view.State
	s.LastTerminal.ID, s.LastTerminal.State = id, state
	return s
}

func saveNext(m *Model, texts ...string) {
	for _, text := range texts {
		m.Update(tea.PasteMsg{Content: text})
		deliver(m, press(m, tea.KeyTab, false))
	}
}

func savedTexts(m *Model) []string {
	if l := saved(m).lists["thread"]; l != nil {
		return l.texts()
	}
	return nil
}

func waitingReason(m *Model) string {
	if l := saved(m).lists["thread"]; l != nil {
		return l.waiting
	}
	return ""
}

func bottomHas(m *Model, want []string) bool {
	rows, _, _ := m.bottom(m.activeTurn(), m.frame, m.now())
	for i := range rows {
		if len(want) > 0 && slices.Equal(rows[i:min(len(rows), i+len(want))], want) {
			return true
		}
	}
	return false
}

func TestNextTabSavesWhileWorkingAndEnterSteers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		update(m, runningTurn("a"))
		m.Update(tea.PasteMsg{Content: "steer before saving"})
		deliver(m, press(m, tea.KeyEnter, false))
		if len(c.steer) != 1 || c.steer[0].Turn != "a" || len(c.start) != 0 {
			t.Fatalf("Enter without saved requests: steer %+v start %+v", c.steer, c.start)
		}
		saveNext(m, "first")
		if len(c.steer) != 1 || len(c.start) != 0 || m.input.text != "" || !slices.Equal(savedTexts(m), []string{"first"}) {
			t.Fatalf("Tab: steer %d start %d box %q saved %q", len(c.steer), len(c.start), m.input.text, savedTexts(m))
		}
		if !bottomHas(m, parts.NextRows(m.frame, parts.NextState{Items: []string{"first"}})) {
			t.Fatal("the saved request is not drawn above the box")
		}
		m.Update(tea.PasteMsg{Content: "steer after saving"})
		deliver(m, press(m, tea.KeyEnter, false))
		if len(c.steer) != 2 || c.steer[1].Text != "steer after saving" || len(c.start) != 0 || !slices.Equal(savedTexts(m), []string{"first"}) {
			t.Fatalf("Enter with a saved request: steer %+v start %+v saved %q", c.steer, c.start, savedTexts(m))
		}
	})
}

func TestNextTabStopsAtTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := nextScreen(t, t.TempDir(), &nextPeer{})
		update(m, runningTurn("a"))
		for range maxNext {
			saveNext(m, "again")
		}
		saveNext(m, "one too many")
		if len(savedTexts(m)) != maxNext || m.input.text != "one too many" || m.notice == "" {
			t.Fatalf("saved %d, box %q, notice %q", len(savedTexts(m)), m.input.text, m.notice)
		}
	})
}

func TestNextStartsOldestOnGoodEnding(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprint("full=", full), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &nextPeer{}
				m := nextScreen(t, t.TempDir(), c)
				m.frame.Full = full
				update(m, runningTurn("a"))
				saveNext(m, "one", "two")
				m.Update(tea.PasteMsg{Content: "still typing"})
				m.printing = true
				update(m, endedTurn("a", p.TurnCompleted))
				update(m, endedTurn("a", p.TurnCompleted))
				if len(c.start) != 1 || c.start[0].Text != "one" || c.start[0].Thread != "thread" || c.start[0].RequestKey == "" || len(c.steer) != 0 {
					t.Fatalf("starts %+v", c.start)
				}
				if !slices.Equal(savedTexts(m), []string{"two"}) || m.input.text != "still typing" {
					t.Fatalf("saved %q, box %q", savedTexts(m), m.input.text)
				}
				printed := slices.Contains(m.printQueue, parts.NextStartedLine(m.frame))
				noticed := m.notice == m.frame.Copy.Next.Started
				if printed == full || noticed != full {
					t.Fatalf("printed %v, notice %q", printed, m.notice)
				}
			})
		})
	}
}

func TestNextHintOnlineOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := nextScreen(t, t.TempDir(), &nextPeer{})
		update(m, runningTurn("a"))
		m.Update(tea.PasteMsg{Content: "typed words"})
		typing := parts.NextHint(m.frame, true, true, false)
		if !bottomHas(m, []string{typing}) {
			t.Fatal("no hint under the box while working with text")
		}
		v := m.View()
		if v.Cursor == nil || !strings.Contains(ansi.Strip(strings.Split(v.Content, "\n")[v.Cursor.Y]), "typed words") {
			t.Fatalf("the caret left the box: %+v", v.Cursor)
		}
		saveNext(m, "")
		savedHint := parts.NextHint(m.frame, true, false, true)
		if !bottomHas(m, []string{savedHint}) {
			t.Fatal("no hint on an empty box with a saved request")
		}
		m.Update(conn.Event{Disconnected: conn.ErrDisconnected})
		if !m.offline() || bottomHas(m, []string{savedHint}) {
			t.Fatal("a hint is shown while offline")
		}
		m.Update(tea.PasteMsg{Content: "typed words"})
		if bottomHas(m, []string{typing}) {
			t.Fatal("a hint is shown while offline with text")
		}
	})
}

func TestNextWaitsWhenTheTurnEndedElsewhere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		m.threads = &historyPeer{history: map[p.ThreadID]p.ThreadReadResult{
			"thread": {Thread: p.Thread{ID: "thread"}}, "other": {Thread: p.Thread{ID: "other"}},
		}}
		open := func(id p.ThreadID) {
			t.Helper()
			m.Update(conversationCall(m, "open", id)())
			if m.options.Thread != id {
				t.Fatalf("open %s: on %s", id, m.options.Thread)
			}
		}
		update(m, runningTurn("a"))
		saveNext(m, "one", "two")
		open("other")
		update(m, endedTurn("a", p.TurnCompleted))
		open("thread")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 0 || waitingReason(m) != nextAway || !slices.Equal(savedTexts(m), []string{"one", "two"}) {
			t.Fatalf("starts %+v waiting %q saved %q", c.start, waitingReason(m), savedTexts(m))
		}
		if !bottomHas(m, parts.NextRows(m.frame, parts.NextState{Items: []string{"one", "two"}, Waiting: nextAway})) {
			t.Fatal("the waiting rows are not drawn above the box")
		}
		update(m, runningTurn("b"))
		update(m, endedTurn("b", p.TurnCompleted))
		if len(c.start) != 1 || c.start[0].Text != "one" || !slices.Equal(savedTexts(m), []string{"two"}) {
			t.Fatalf("the next good ending: starts %+v saved %q", c.start, savedTexts(m))
		}
	})
}

func TestNextStartRetryReusesItsKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := errors.New("lost reply")
		c := &nextPeer{fail: []error{lost}}
		m := nextScreen(t, t.TempDir(), c)
		update(m, runningTurn("a"))
		saveNext(m, "one", "two")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 2 || !reflect.DeepEqual(c.start[0], c.start[1]) || c.start[0].Text != "one" || !slices.Equal(savedTexts(m), []string{"two"}) || waitingReason(m) != "" {
			t.Fatalf("a lost reply: starts %+v saved %q", c.start, savedTexts(m))
		}

		c = &nextPeer{fail: []error{lost, lost}}
		m = nextScreen(t, t.TempDir(), c)
		update(m, runningTurn("a"))
		saveNext(m, "one", "two")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 2 || !reflect.DeepEqual(c.start[0], c.start[1]) || !slices.Equal(savedTexts(m), []string{"one", "two"}) || waitingReason(m) != nextUnsent || m.sending {
			t.Fatalf("an unsent start: starts %+v saved %q waiting %q", c.start, savedTexts(m), waitingReason(m))
		}
		update(m, runningTurn("b"))
		update(m, endedTurn("b", p.TurnCompleted))
		if len(c.start) != 3 || !reflect.DeepEqual(c.start[2], c.start[0]) || !slices.Equal(savedTexts(m), []string{"two"}) {
			t.Fatalf("the later start did not reuse the key: %+v", c.start)
		}
	})
}

func askingTurn() view.State {
	s := runningTurn("a")
	s.Approvals = map[string]p.Approval{"approval": {ID: "approval", Turn: "a", Revision: 1, SHA256: "digest"}}
	return s
}

func TestNextWaitsAfterAnEndingThatNeedsThePerson(t *testing.T) {
	asked := askingTurn()
	for _, tc := range []struct {
		name, want string
		end        []view.State
	}{
		{"failed", nextFailed, []view.State{endedTurn("a", p.TurnFailed)}},
		{"stopped", nextStopped, []view.State{endedTurn("a", p.TurnStopped)}},
		{"asking", nextNeedsAnswer, []view.State{asked}},
		{"asked-then-stopped", nextStopped, []view.State{asked, endedTurn("a", p.TurnStopped)}},
		{"asked-then-failed", nextFailed, []view.State{asked, endedTurn("a", p.TurnFailed)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &nextPeer{}
				m := nextScreen(t, t.TempDir(), c)
				update(m, runningTurn("a"))
				saveNext(m, "one", "two")
				for _, s := range tc.end {
					update(m, s)
				}
				if len(c.start) != 0 || waitingReason(m) != tc.want {
					t.Fatalf("starts %+v waiting %q", c.start, waitingReason(m))
				}
				if !bottomHas(m, parts.NextRows(m.frame, parts.NextState{Items: []string{"one", "two"}, Waiting: tc.want})) {
					t.Fatal("the waiting rows are not drawn above the box")
				}
				update(m, runningTurn("b"))
				if waitingReason(m) != "" || len(c.start) != 0 {
					t.Fatalf("a new turn: waiting %q starts %+v", waitingReason(m), c.start)
				}
				update(m, endedTurn("b", p.TurnCompleted))
				if len(c.start) != 1 || c.start[0].Text != "one" || !slices.Equal(savedTexts(m), []string{"two"}) {
					t.Fatalf("the next good ending: starts %+v saved %q", c.start, savedTexts(m))
				}
			})
		})
	}
}

func TestNextStartsAfterAnAnsweredTurnEndsWell(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  []view.State
	}{
		{"answered-runs-on", []view.State{askingTurn(), runningTurn("a"), endedTurn("a", p.TurnCompleted)}},
		{"answer-and-ending-together", []view.State{askingTurn(), endedTurn("a", p.TurnCompleted)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &nextPeer{}
				m := nextScreen(t, t.TempDir(), c)
				update(m, runningTurn("a"))
				saveNext(m, "one", "two")
				for i, s := range tc.end {
					update(m, s)
					want := ""
					if i == 0 {
						want = nextNeedsAnswer
					}
					if waitingReason(m) != want {
						t.Fatalf("state %d: waiting %q, want %q", i, waitingReason(m), want)
					}
				}
				update(m, endedTurn("a", p.TurnCompleted))
				if len(c.start) != 1 || c.start[0].Text != "one" || !slices.Equal(savedTexts(m), []string{"two"}) {
					t.Fatalf("starts %+v saved %q", c.start, savedTexts(m))
				}
			})
		})
	}
}

func TestNextTabTakesTheNewestBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		update(m, runningTurn("a"))
		saveNext(m, "one", "two")
		deliver(m, press(m, tea.KeyTab, false))
		if m.input.text != "two" || !slices.Equal(savedTexts(m), []string{"one"}) {
			t.Fatalf("while working: box %q saved %q", m.input.text, savedTexts(m))
		}
		update(m, endedTurn("a", p.TurnFailed))
		deliver(m, press(m, tea.KeyEscape, false))
		deliver(m, press(m, tea.KeyTab, false))
		if m.input.text != "one" || len(savedTexts(m)) != 0 || waitingReason(m) != nextFailed || len(c.start)+len(c.steer) != 0 {
			t.Fatalf("while waiting: box %q saved %q waiting %q", m.input.text, savedTexts(m), waitingReason(m))
		}
	})
}

func TestNextRestartReturnsSavedRequestsToTheDraft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		m := nextScreen(t, dir, &nextPeer{})
		update(m, runningTurn("a"))
		saveNext(m, "one", "two\nlines")
		m.Update(tea.PasteMsg{Content: "draft"})

		c := &nextPeer{}
		fresh := nextScreen(t, dir, c)
		want := "draft\n\none\n\ntwo\nlines"
		if fresh.input.text != want || len(savedTexts(fresh)) != 0 || saved(fresh).restored != 2 {
			t.Fatalf("box %q saved %q restored %d", fresh.input.text, savedTexts(fresh), saved(fresh).restored)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || filepath.Join(dir, entries[0].Name()) != fresh.draftPath {
			t.Fatalf("draft files %v: %v", entries, err)
		}
		if !bottomHas(fresh, []string{parts.NextDraftRestoredLine(fresh.frame, 2)}) {
			t.Fatal("the restored line is not drawn")
		}
		update(fresh, runningTurn("a"))
		update(fresh, endedTurn("a", p.TurnCompleted))
		if len(c.start)+len(c.steer) != 0 {
			t.Fatalf("a restart sent %+v %+v", c.start, c.steer)
		}
		if again := nextScreen(t, dir, &nextPeer{}); again.input.text != want || saved(again).restored != 0 {
			t.Fatalf("a second restart: box %q restored %d", again.input.text, saved(again).restored)
		}
	})
}
