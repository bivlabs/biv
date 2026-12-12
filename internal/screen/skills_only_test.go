package screen

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	skillpack "github.com/bivlabs/biv/skills"
	"github.com/charmbracelet/x/ansi"
)

type skillsAskListFake struct {
	skills []PackSkill
	err    error
	asked  []string
}

func (f *skillsAskListFake) list(_ context.Context, workspace string) ([]PackSkill, error) {
	f.asked = append(f.asked, workspace)
	return slices.Clone(f.skills), f.err
}

func skillsAskFixture() *skillsAskListFake {
	return &skillsAskListFake{skills: []PackSkill{{"bug-hunt", "bug-hunt"}, {"git-ops", "git-ops"}, {"office-make", "office-make"}, {"page-build", "page-build"}}}
}

func skillsAskScreen(t *testing.T, fake *skillsAskListFake, off ...string) (*Model, *composerPeer) {
	t.Helper()
	m, c := composeScreen(t)
	m.options.Workspace = "/work/space"
	if fake != nil {
		m.options.Skills = fake.list
	}
	switches := &skillsOffFake{off: off}
	m.options.SkillsOff = switches.read
	return m, c
}

func skillsAskOnScreen(m *Model, titles []string) bool {
	screen := ansi.Strip(m.View().Content)
	for _, row := range parts.SkillsAnswer(m.frame, titles) {
		if row = strings.TrimSpace(ansi.Strip(row)); !strings.Contains(screen, row) {
			return false
		}
	}
	return true
}

func TestSkillsAskAnswersFromTheListOnANewConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := skillsAskFixture()
		fake.skills = append(fake.skills, PackSkill{"own-notes", "Meeting notes"})
		m, c := skillsAskScreen(t, fake, "pack/bug-hunt")
		toolLimitSend(t, m, "뭘 할 수 있어?")
		if len(c.start) != 0 || !slices.Equal(fake.asked, []string{"/work/space"}) || m.input.text != "" || m.notice != "" {
			t.Fatalf("starts %+v asked %v box %q notice %q", c.start, fake.asked, m.input.text, m.notice)
		}
		answer := slot[skillsAskSlot](m)
		if !slices.Equal(answer.shown, []string{"git-ops", "office-make", "page-build", "own-notes"}) {
			t.Fatalf("answer named %v", answer.shown)
		}
		var want []string
		for _, id := range answer.shown[:3] {
			w, _ := skillpack.WordsFor(id)
			want = append(want, w.En)
		}
		if want = append(want, "Meeting notes"); !slices.Equal(answer.titles, want) {
			t.Fatalf("answer titles %q, want %q", answer.titles, want)
		}
		if !slices.Equal(skillsAskRows(m, m.frame, 0), parts.SkillsAnswer(m.frame, want)) || !skillsAskOnScreen(m, want) {
			t.Fatal("the card with the switched-on titles is not on the screen")
		}
		m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
		if m.input.text != "x" || !skillsAskOnScreen(m, want) {
			t.Fatalf("the card left on a key press: box %q", m.input.text)
		}
	})
}

func TestSkillsAskEmptyListHandsTheCardAnEmptySlice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := skillsAskFixture()
		m, _ := skillsAskScreen(t, fake, "pack/bug-hunt", "pack/git-ops", "pack/office-make", "pack/page-build")
		toolLimitSend(t, m, "what skills do you have?")
		answer := slot[skillsAskSlot](m)
		if !answer.on || answer.titles == nil || len(answer.titles) != 0 || m.notice != "" || !skillsAskOnScreen(m, []string{}) {
			t.Fatalf("answer %+v notice %q", *answer, m.notice)
		}
	})
}

func TestSkillsAskFailedListShowsNoCard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := skillsAskScreen(t, &skillsAskListFake{err: errors.New("down")})
		toolLimitSend(t, m, "what skills do you have?")
		if len(c.start) != 0 || slot[skillsAskSlot](m).on || skillsAskRows(m, m.frame, 0) != nil || m.notice == "" || skillsAskOnScreen(m, nil) {
			t.Fatalf("starts %+v answer %+v notice %q", c.start, *slot[skillsAskSlot](m), m.notice)
		}
	})
}

func TestSkillsAskCardPrintsIntoTheHistoryWhereItWasAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := skillsAskScreen(t, skillsAskFixture())
		m.frame.Full = false
		m.printing = true
		done := func(ids ...string) view.State {
			s := view.State{Items: map[p.ItemID]p.Item{}, Threads: map[p.ThreadID]p.Thread{m.options.Thread: {ID: m.options.Thread, Turns: 1}}}
			for _, id := range ids {
				s.Order = append(s.Order, p.ItemID(id))
				s.Items[p.ItemID(id)] = p.Item{ID: p.ItemID(id), Turn: "turn", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Done: id}}
			}
			return s
		}
		m.Update(done("first"))
		before := len(m.printQueue)
		if before == 0 {
			t.Fatal("the finished item was not printed")
		}
		toolLimitSend(t, m, "스킬 뭐 있어?")
		card := parts.SkillsAnswer(m.frame, slot[skillsAskSlot](m).titles)
		if got := m.printQueue[before:]; !slices.Equal(got, card) || skillsAskRows(m, m.frame, 1) != nil {
			t.Fatalf("printed after the item %q, want the card", got)
		}
		m.Update(done("first", "second"))
		if after := m.printQueue[before+len(card):]; len(after) != 1 || slices.Contains(after, card[0]) {
			t.Fatalf("printed after the card %q", after)
		}
		fresh, _ := skillsAskScreen(t, skillsAskFixture())
		fresh.frame.Full = false
		fresh.printing = true
		toolLimitSend(t, fresh, "what skills do you have?")
		titles := slot[skillsAskSlot](fresh).titles
		if len(fresh.printQueue) != 0 || !skillsAskOnScreen(fresh, titles) {
			t.Fatalf("printed %q before the conversation began", fresh.printQueue)
		}
		fresh.Update(done("first"))
		card = parts.SkillsAnswer(fresh.frame, titles)
		at := slices.Index(fresh.printQueue, card[0])
		if at < 0 || !slices.Equal(fresh.printQueue[at:at+len(card)], card) || at+len(card) != len(fresh.printQueue)-1 {
			t.Fatalf("history %q", fresh.printQueue)
		}
	})
}

func TestSkillsAskMidConversationGoesToTheModelUnlessItNamesBiv(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := skillsAskFixture()
		m, c := skillsAskScreen(t, fake)
		m.Update(view.State{Threads: map[p.ThreadID]p.Thread{m.options.Thread: {ID: m.options.Thread, Turns: 1}}})
		toolLimitSend(t, m, "뭘 할 수 있어?")
		if len(c.start) != 1 || c.start[0].Text != "뭘 할 수 있어?" || len(fake.asked) != 0 {
			t.Fatalf("a question about the work was not sent as typed: starts %+v asked %v", c.start, fake.asked)
		}
		m.Update(tea.PasteMsg{Content: "스킬 뭐 있어?"})
		sendKey(t, m, tea.KeyEnter)
		if len(c.start) != 1 || len(fake.asked) != 1 || len(slot[skillsAskSlot](m).shown) != 4 {
			t.Fatalf("a question naming the skills was sent: starts %+v asked %v", c.start, fake.asked)
		}
	})
}

func TestSkillsAskWithoutAListSaysSoAndSendsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := skillsAskScreen(t, nil)
		m.Update(tea.PasteMsg{Content: "what skills do you have?"})
		if cmd := press(m, tea.KeyEnter, false); cmd != nil {
			m.Update(cmd())
		}
		if len(c.start) != 0 || m.input.text != "what skills do you have?" || m.notice == "" {
			t.Fatalf("starts %+v box %q notice %q", c.start, m.input.text, m.notice)
		}
	})
}

func TestSkillsOnlyLeavesEveryOtherSkillOffForThatRequestAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := skillsAskFixture()
		m, c := skillsAskScreen(t, fake, "pack/zeta")
		toolLimitSend(t, m, "이번엔 발표 자료 만드는 것만 써. 분기 보고 만들어 줘")
		said := m.notice
		toolLimitSend(t, m, "다음 것도 해 줘")
		if len(c.start) != 2 || c.start[0].Text != "이번엔 발표 자료 만드는 것만 써. 분기 보고 만들어 줘" ||
			!slices.Equal(skillsOffOf(c.start[0]), []string{"pack/bug-hunt", "pack/git-ops", "pack/page-build", "pack/zeta"}) || said == "" {
			t.Fatalf("first start %+v notice %q", c.start, said)
		}
		if !slices.Equal(skillsOffOf(c.start[1]), []string{"pack/zeta"}) || len(fake.asked) != 1 || m.notice != "" {
			t.Fatalf("the next request kept it: %+v asked %v notice %q", c.start[1], fake.asked, m.notice)
		}
	})
}

func TestSkillsOnlyKeepsToolLimitsPlanningAndTheOnceInstruction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := skillsAskScreen(t, skillsAskFixture())
		toolLimitSend(t, m, "이번만 테스트도 돌려 줘. only use the slides one this time, without the browser. 계획부터 세워 줘")
		o := c.start[0].Options
		if o == nil || !slices.Equal(o.ToolsOff, []string{p.ToolGroupBrowser}) || o.Mode != p.TurnModePlan || o.Instruction != "테스트도 돌려 줘" ||
			!slices.Equal(o.SkillsOff, []string{"pack/bug-hunt", "pack/git-ops", "pack/page-build"}) {
			t.Fatalf("options %+v", o)
		}
	})
}

func TestSkillsOnlyChangesNothingUnlessTheWordsFitOneSwitchedOnSkill(t *testing.T) {
	for _, c := range []struct {
		name, text string
		fake       *skillsAskListFake
		said       bool
	}{
		{"unknown", "이번엔 foo 스킬만 써", skillsAskFixture(), true},
		{"unknown without calling it a skill", "이번엔 파이썬만 써", skillsAskFixture(), false},
		{"ambiguous", "only use the page git one", skillsAskFixture(), true},
		{"several", "only use the slides one, and only use the git one", skillsAskFixture(), true},
		{"switched off", "이번엔 깃 스킬만 써", skillsAskFixture(), true},
		{"unreadable", "only use the slides one", &skillsAskListFake{err: errors.New("down")}, true},
		{"no list", "only use the slides one", nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, peer := skillsAskScreen(t, c.fake, "pack/git-ops")
				toolLimitSend(t, m, c.text)
				if len(peer.start) != 1 || !slices.Equal(skillsOffOf(peer.start[0]), []string{"pack/git-ops"}) || (m.notice != "") != c.said {
					t.Fatalf("starts %+v notice %q", peer.start, m.notice)
				}
			})
		})
	}
}

func TestSkillsWordsAloneNeverAskForTheListAndSendTheSameBytes(t *testing.T) {
	for _, text := range []string{"fix the failing test", "just use git to revert it", "파이썬만 써 줘", "이번엔 보고서만 써 줘", "add a slides-only mode to the page",
		"write a page about what you can do", "what can you do about this?", "do this without the browser"} {
		synctest.Test(t, func(t *testing.T) {
			fake := skillsAskFixture()
			with, a := skillsAskScreen(t, fake, "pack/git-ops")
			without, b := skillsAskScreen(t, nil, "pack/git-ops")
			toolLimitSend(t, with, text)
			toolLimitSend(t, without, text)
			got, _ := json.Marshal(a.start[0].Options)
			want, _ := json.Marshal(b.start[0].Options)
			if len(fake.asked) != 0 || string(got) != string(want) || a.start[0].Text != b.start[0].Text || with.notice != without.notice {
				t.Fatalf("%q: asked %v options %s, want %s", text, fake.asked, got, want)
			}
		})
	}
}

func TestSkillsOnlySavedNextRequestIsLimitedAndSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := skillsAskFixture()
		c := &nextPeer{}
		m := nextScreen(t, t.TempDir(), c)
		m.options.Skills = fake.list
		update(m, runningTurn("a"))
		saveNext(m, "only use the slides one this time. make the deck")
		update(m, endedTurn("a", p.TurnCompleted))
		if len(c.start) != 1 || !slices.Equal(skillsOffOf(c.start[0]), []string{"pack/bug-hunt", "pack/git-ops", "pack/page-build"}) ||
			m.notice == "" || m.notice == m.frame.Copy.Next.Started {
			t.Fatalf("starts %+v notice %q", c.start, m.notice)
		}
	})
}

func TestSkillsOnlyRetryResendsTheSettledOptions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := skillsAskFixture()
		m, _ := skillsAskScreen(t, fake)
		peer := &faultPeer{err: &p.Error{Code: p.CodeInternal, Message: "x"}}
		m.peer = peer
		m.Update(tea.PasteMsg{Content: "only use the slides one this time"})
		sendKey(t, m, tea.KeyEnter)
		sendKey(t, m, tea.KeyEnter)
		want := []string{"pack/bug-hunt", "pack/git-ops", "pack/page-build"}
		if len(peer.start) != 2 || !slices.Equal(skillsOffOf(peer.start[0]), want) || !slices.Equal(skillsOffOf(peer.start[1]), want) || len(fake.asked) != 1 {
			t.Fatalf("starts %+v asked %v", peer.start, fake.asked)
		}
	})
}
