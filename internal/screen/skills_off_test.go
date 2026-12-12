package screen

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type skillsOffFake struct {
	off   []string
	err   error
	calls int
}

func (f *skillsOffFake) read() (*p.TurnOptions, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if len(f.off) == 0 {
		return nil, nil
	}
	return &p.TurnOptions{SkillsOff: slices.Clone(f.off)}, nil
}

func skillsOffOf(q p.TurnStartParams) []string {
	if q.Options == nil {
		return nil
	}
	return q.Options.SkillsOff
}

func TestTypedRequestCarriesTheSwitchedOffSkillsAsReadNow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &skillsOffFake{off: []string{"pack/alpha", "pack/zeta"}}
		m, c := composeScreen(t)
		m.options.SkillsOff = fake.read
		m.Update(tea.PasteMsg{Content: "first"})
		sendKey(t, m, tea.KeyEnter)
		fake.off = []string{"pack/beta"}
		m.Update(tea.PasteMsg{Content: "second"})
		sendKey(t, m, tea.KeyEnter)
		if len(c.start) != 2 || !slices.Equal(skillsOffOf(c.start[0]), []string{"pack/alpha", "pack/zeta"}) || !slices.Equal(skillsOffOf(c.start[1]), []string{"pack/beta"}) || m.notice != "" {
			t.Fatalf("starts %+v notice %q", c.start, m.notice)
		}
	})
}

func TestNoReaderOrNoSwitchedOffSkillSendsNoOptionsAndNoNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := composeScreen(t)
		m.Update(tea.PasteMsg{Content: "no reader"})
		sendKey(t, m, tea.KeyEnter)
		fake := &skillsOffFake{}
		m.options.SkillsOff = fake.read
		m.Update(tea.PasteMsg{Content: "empty list"})
		sendKey(t, m, tea.KeyEnter)
		if len(c.start) != 2 || c.start[0].Options != nil || c.start[1].Options != nil || fake.calls != 1 || m.notice != "" {
			t.Fatalf("starts %+v calls %d notice %q", c.start, fake.calls, m.notice)
		}
	})
}

func TestUnreadableListSendsNoOptionsAndSetsTheNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &skillsOffFake{err: errors.New("unreadable")}
		m, c := composeScreen(t)
		m.options.SkillsOff = fake.read
		m.Update(tea.PasteMsg{Content: "plain"})
		sendKey(t, m, tea.KeyEnter)
		if len(c.start) != 1 || c.start[0].Options != nil || m.notice == "" {
			t.Fatalf("starts %+v notice %q", c.start, m.notice)
		}
	})
}

func TestSavedNextRequestCarriesTheListAndKeepsTheUnreadableNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &skillsOffFake{off: []string{"pack/alpha"}}
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		m.options.SkillsOff = fake.read
		update(m, runningTurn("a"))
		saveNext(m, "later")
		fake.off = []string{"pack/beta", "pack/alpha"}
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 1 || c.start[0].Text != "later" || !slices.Equal(skillsOffOf(c.start[0]), []string{"pack/beta", "pack/alpha"}) {
			t.Fatalf("starts %+v", c.start)
		}
		update(m, runningTurn("b"))
		saveNext(m, "after")
		fake.err = errors.New("unreadable")
		update(m, endedTurn("b", p.TurnCompleted))
		if len(c.start) != 2 || c.start[1].Text != "after" || c.start[1].Options != nil || m.notice != m.words("Couldn't read the list of switched-off skills, so every skill is on for this request.", "꺼 둔 스킬 목록을 읽지 못해서 이번 요청에는 모든 스킬이 켜져 있어요.") {
			t.Fatalf("starts %+v notice %q", c.start, m.notice)
		}
	})
}

func TestRetriedRequestKeepsTheListItWasFirstSentWith(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &skillsOffFake{off: []string{"pack/alpha"}}
		m, _ := composeScreen(t)
		m.options.SkillsOff = fake.read
		peer := &faultPeer{err: &p.Error{Code: p.CodeInternal, Message: "x"}}
		m.peer = peer
		m.Update(tea.PasteMsg{Content: "again"})
		sendKey(t, m, tea.KeyEnter)
		fake.off = []string{"pack/beta"}
		sendKey(t, m, tea.KeyEnter)
		if len(peer.start) != 2 || !slices.Equal(skillsOffOf(peer.start[0]), []string{"pack/alpha"}) || !slices.Equal(skillsOffOf(peer.start[1]), []string{"pack/alpha"}) || fake.calls != 1 {
			t.Fatalf("starts %+v calls %d", peer.start, fake.calls)
		}
	})
}
