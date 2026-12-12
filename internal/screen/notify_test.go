package screen

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type notifyFixture struct {
	m     *Model
	now   time.Time
	rings int
}

func notifyScreen(t *testing.T, lang string) *notifyFixture {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	f := &notifyFixture{now: time.Unix(4000, 0).UTC()}
	f.m = New(Options{Thread: "thread", Language: lang, DraftDir: t.TempDir()}, nil)
	f.m.now = func() time.Time { return f.now }
	slot[notifySlot](f.m).ring = func() tea.Cmd { f.rings++; return nil }
	f.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return f
}

func (f *notifyFixture) sync(s view.State) { f.m.Update(s) }

func notifyRunning(id p.TurnID, started time.Time, card bool) view.State {
	var s view.State
	if card {
		d := p.Display{Title: "Share the page?"}
		a := p.Approval{ID: "z", Revision: 4, SHA256: "digest", Item: "page", Turn: id, Effect: p.EffectOutbound, Display: d}
		s = detailState(p.Item{Kind: p.ItemApproval, ID: a.Item, Turn: id, State: p.ItemRunning, Display: d})
		s.Approvals = map[string]p.Approval{a.ID: a}
	}
	s.ActiveTurns = map[p.TurnID]p.Turn{id: {ID: id, Thread: "thread", StartedAt: started}}
	return s
}

func notifyEnded(id p.TurnID, state p.TurnState) view.State {
	var s view.State
	s.LastTerminal.ID, s.LastTerminal.State = id, state
	return s
}

func TestNotifyTitleFollowsTheWork(t *testing.T) {
	var titles [2][]string
	for i, lang := range []string{"en", "ko"} {
		f := notifyScreen(t, lang)
		step := func(s view.State) string {
			t.Helper()
			f.sync(s)
			got := f.m.View().WindowTitle
			if got != notifyTitle(f.m) {
				t.Fatalf("%s: View title %q, notifyTitle %q", lang, got, notifyTitle(f.m))
			}
			return got
		}
		idle := step(notifyEnded("old", p.TurnCompleted))
		working := step(notifyRunning("a", f.now, false))
		needs := step(notifyRunning("a", f.now, true))
		done := step(notifyEnded("a", p.TurnCompleted))
		if again := step(notifyRunning("b", f.now, false)); again != working {
			t.Fatalf("%s: working again %q, first %q", lang, again, working)
		}
		stopped := step(notifyEnded("b", p.TurnFailed))
		titles[i] = []string{idle, working, needs, done, stopped}
	}
	for i, list := range titles {
		for a := range list {
			for b := range a {
				if list[a] == list[b] {
					t.Fatalf("language %d: titles %d and %d are both %q", i, a, b, list[a])
				}
			}
		}
	}
	for j := range titles[0] {
		if j > 0 && titles[0][j] == titles[1][j] {
			t.Fatalf("title %d is the same in both languages: %q", j, titles[0][j])
		}
	}
}

func TestNotifyTitleOnEveryPathOfView(t *testing.T) {
	f := notifyScreen(t, "en")
	f.sync(notifyRunning("a", f.now, false))
	m := f.m
	check := func(name string) {
		t.Helper()
		v := m.View()
		if v.WindowTitle != notifyTitle(m) || v.WindowTitle == "" || !v.ReportFocus {
			t.Fatalf("%s: title %q (want %q), report focus %v", name, v.WindowTitle, notifyTitle(m), v.ReportFocus)
		}
	}
	check("normal")
	m.list = &conversationList{}
	check("conversation list")
	m.list = nil
	m.help = true
	check("help")
	m.help = false
	m.Update(tea.WindowSizeMsg{Width: 10, Height: 2})
	if m.frame.Size != parts.Tiny {
		t.Fatalf("size %v is not tiny", m.frame.Size)
	}
	check("tiny")
	m.list = &conversationList{}
	check("tiny with the list")
}

func TestNotifyBellWhenLongWorkEnds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ran   time.Duration
		state p.TurnState
		want  int
	}{
		{"short work", 5 * time.Second, p.TurnCompleted, 0},
		{"exactly the threshold", notifyLong, p.TurnCompleted, 0},
		{"long work finished", 45 * time.Second, p.TurnCompleted, 1},
		{"long work failed", 45 * time.Second, p.TurnFailed, 1},
		{"long work stopped by the person", 45 * time.Second, p.TurnStopped, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := notifyScreen(t, "en")
			started := f.now
			f.sync(notifyRunning("a", started, false))
			f.now = f.now.Add(tc.ran)
			ended := notifyEnded("a", tc.state)
			f.sync(ended)
			if f.rings != tc.want {
				t.Fatalf("rings %d, want %d", f.rings, tc.want)
			}
			f.sync(ended)
			if f.rings != tc.want {
				t.Fatalf("a second sync of the same state rang: %d, want %d", f.rings, tc.want)
			}
		})
	}
}

func TestNotifyNoBellWithoutAStartTime(t *testing.T) {
	f := notifyScreen(t, "en")
	f.m.Update(tea.BlurMsg{})
	f.sync(notifyRunning("a", time.Time{}, false))
	f.sync(notifyRunning("a", time.Time{}, true))
	f.sync(notifyEnded("a", p.TurnCompleted))
	if f.rings != 1 {
		t.Fatalf("rings %d, want 1 (the card to an away window only)", f.rings)
	}
}

func TestNotifyBellWhenBivNeedsThePerson(t *testing.T) {
	for _, tc := range []struct {
		name    string
		message tea.Msg
		age     time.Duration
		want    int
	}{
		{"window away", tea.BlurMsg{}, 5 * time.Second, 1},
		{"window back in front", tea.FocusMsg{}, 5 * time.Second, 0},
		{"in front but work is old", tea.FocusMsg{}, 45 * time.Second, 1},
		{"no focus report ever", nil, 5 * time.Second, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := notifyScreen(t, "en")
			started := f.now
			if tc.message != nil {
				f.m.Update(tc.message)
			}
			f.sync(notifyRunning("a", started, false))
			f.now = f.now.Add(tc.age)
			f.sync(notifyRunning("a", started, true))
			if f.rings != tc.want {
				t.Fatalf("rings %d, want %d", f.rings, tc.want)
			}
			f.sync(notifyRunning("a", started, true))
			if f.rings != tc.want {
				t.Fatalf("the same card rang again: %d, want %d", f.rings, tc.want)
			}
		})
	}
	t.Run("card already waiting when the screen opened", func(t *testing.T) {
		f := notifyScreen(t, "en")
		f.m.Update(tea.BlurMsg{})
		started := f.now
		f.now = f.now.Add(time.Minute)
		f.sync(notifyRunning("a", started, true))
		f.sync(notifyRunning("a", started, true))
		if f.rings != 0 {
			t.Fatalf("rings %d, want 0", f.rings)
		}
	})
}
