package screen

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

type gateRecorder struct {
	decisions []p.ApprovalDecideParams
	answers   []p.QuestionAnswerParams
	stops     []p.TurnStopParams
	stop      func(context.Context, p.TurnStopParams) error
	pauses    []p.ComputerPauseParams
	err       error
}

func (r *gateRecorder) DecideApproval(_ context.Context, v p.ApprovalDecideParams) (p.ApprovalResult, error) {
	r.decisions = append(r.decisions, v)
	return p.ApprovalResult{Approval: p.Approval{ID: v.ID, Decision: &v.Decision}}, r.err
}

func (r *gateRecorder) AnswerQuestion(_ context.Context, v p.QuestionAnswerParams) (p.QuestionResult, error) {
	r.answers = append(r.answers, v)
	return p.QuestionResult{Question: p.Question{ID: v.ID, Answer: &v.Answer}}, r.err
}

func (r *gateRecorder) StopTurn(ctx context.Context, v p.TurnStopParams) (p.TurnResult, error) {
	if r.stop != nil {
		return p.TurnResult{}, r.stop(ctx, v)
	}
	r.stops = append(r.stops, v)
	return p.TurnResult{}, nil
}

func (r *gateRecorder) PauseComputer(_ context.Context, v p.ComputerPauseParams) (p.ComputerResult, error) {
	r.pauses = append(r.pauses, v)
	return p.ComputerResult{}, nil
}

func gateFixture(t *testing.T, lang string) (*Model, *gateRecorder, *time.Time, view.State) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Workspace: "bookshop", Thread: "thread", Language: lang, DraftDir: t.TempDir()}, nil)
	now := time.Unix(4000, 0).UTC()
	m.now = func() time.Time { return now }
	peer := &gateRecorder{}
	m.gates.peer = peer
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	d := p.Display{Title: m.words("Share the page?", "페이지를 공개할까요?"), Summary: m.words("People with the link can see the page.", "링크가 있는 사람이 페이지를 볼 수 있어요.")}
	a := p.Approval{ID: "z", Revision: 4, SHA256: "shown-digest", Item: "page", Turn: "t", Effect: p.EffectOutbound, Display: d}
	q := p.Question{ID: "a", Revision: 8, SHA256: "question-digest", Turn: "t", AllowText: true,
		Display: p.Display{Title: m.words("Which style?", "어떤 분위기로 만들까요?"), Doing: m.words("Choose a look for the page.", "마음에 드는 느낌을 골라 주세요.")},
		Choices: []p.Choice{{ID: "paper", Label: m.words("Paper (Recommended)", "종이 느낌 (추천)")}, {ID: "night", Label: m.words("Night", "밤 서재")}},
	}
	state := detailState(p.Item{Kind: p.ItemApproval, ID: a.Item, Turn: "t", State: p.ItemRunning, Display: d},
		p.Item{Kind: p.ItemQuestion, ID: "style", Turn: "t", State: p.ItemRunning, Display: q.Display})
	state.ActiveTurns = map[p.TurnID]p.Turn{"t": {ID: "t", Thread: "thread"}}
	state.Approvals, state.Questions = map[string]p.Approval{a.ID: a}, map[string]p.Question{q.ID: q}
	return m, peer, &now, state
}

func sendKey(t *testing.T, m *Model, code rune) {
	t.Helper()
	cmd := press(m, code, false)
	if cmd == nil {
		t.Fatal("expected a request")
	}
	m.Update(cmd())
}

func TestEscapeSkipsRequiredInterviewCard(t *testing.T) {
	m, r, _, s := gateFixture(t, "en")
	q := s.Questions["a"]
	q.Interview, q.Required = 1, true
	s.Approvals, s.Questions[q.ID] = nil, q
	m.Update(s)
	m.View()
	sendKey(t, m, tea.KeyEscape)
	if len(r.answers) != 1 || r.answers[0].ID != q.ID || r.answers[0].Revision != q.Revision ||
		r.answers[0].SHA256 != q.SHA256 || !reflect.DeepEqual(r.answers[0].Answer, p.Answer{}) || m.gates.front() != nil {
		t.Fatalf("deferred card: %+v", r.answers)
	}
}

func TestRiskNeedsVisibleTimeAndTwoDistinctEnters(t *testing.T) {
	for _, effect := range []p.Effect{p.EffectIrreversible, p.EffectUnknown, "future-effect", ""} {
		t.Run(string(effect), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, peer, now, s := gateFixture(t, "en")
				a := s.Approvals["z"]
				a.Effect = effect
				s.Approvals[a.ID] = a
				m.Update(s)
				*now = now.Add(time.Hour)
				if press(m, tea.KeyEnter, false) != nil {
					t.Fatal("acted before first draw")
				}
				m.View()
				*now = now.Add(499 * time.Millisecond)
				if press(m, tea.KeyEnter, false) != nil || strings.Contains(m.View().Content, "again to allow") {
					t.Fatal("early key sent or armed")
				}
				*now = now.Add(time.Millisecond)
				if press(m, tea.KeyEnter, false) != nil || !strings.Contains(m.View().Content, "again to allow") {
					t.Fatal("first eligible key did not arm")
				}
				if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}); cmd != nil {
					t.Fatal("key repeat confirmed")
				}
				send := press(m, tea.KeyEnter, false)
				if send == nil || press(m, tea.KeyEnter, false) != nil {
					t.Fatal("expected one request in flight")
				}
				m.Update(send())
				if len(peer.decisions) != 1 {
					t.Fatal(peer.decisions)
				}
				v := peer.decisions[0]
				if v.ID != a.ID || v.Revision != a.Revision || v.SHA256 != a.SHA256 || v.Decision != p.DecisionApprove || v.RequestKey == "" {
					t.Fatalf("wrong binding: %+v", v)
				}
			})
		})
	}
}

func TestQueueOrdinaryDecisionThenQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _, s := gateFixture(t, "ko")
		m.Update(s)
		if !strings.Contains(ansi.Strip(m.View().Content), "대기 1 / 2") {
			t.Fatal("missing counter")
		}
		sendKey(t, m, tea.KeyEnter)
		frame := ansi.Strip(m.View().Content)
		if len(r.decisions) != 1 || r.decisions[0].ID != "z" || r.decisions[0].Decision != p.DecisionApprove ||
			!strings.Contains(frame, "✓ 허용함 · 페이지를 공개할까요?") || !strings.Contains(frame, "대기 1 / 1") {
			t.Fatal(frame)
		}
		press(m, tea.KeyDown, false)
		sendKey(t, m, tea.KeyEnter)
		if len(r.answers) != 1 || r.answers[0].Revision != 8 || r.answers[0].SHA256 != "question-digest" || r.answers[0].RequestKey == "" ||
			!reflect.DeepEqual(r.answers[0].Answer, p.Answer{Choices: []string{"night"}}) ||
			!strings.Contains(ansi.Strip(m.View().Content), "✓ 어떤 분위기로 만들까요? → 밤 서재") {
			t.Fatal(r.answers, m.View().Content)
		}
	})
}

func TestQuestionTextAndMultipleChoice(t *testing.T) {
	for _, multiple := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			m, r, _, s := gateFixture(t, "en")
			q := s.Questions["a"]
			q.Multiple = multiple
			s.Approvals, s.Questions["a"] = nil, q
			m.Update(s)
			m.View()
			if multiple {
				m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
			}
			press(m, tea.KeyDown, false)
			press(m, tea.KeyDown, false)
			m.Update(tea.PasteMsg{Content: "옅은 "})
			m.Update(tea.KeyPressMsg{Code: tea.KeyExtended, Text: "파랑"})
			v := m.View()
			if v.Cursor == nil || !strings.Contains(strings.Split(ansi.Strip(v.Content), "\n")[v.Cursor.Y], "› 옅은 파랑") {
				t.Fatal("cursor not on free answer")
			}
			sendKey(t, m, tea.KeyEnter)
			want := p.Answer{Text: "옅은 파랑"}
			if multiple {
				want.Choices = []string{"paper"}
			}
			if len(r.answers) != 1 || !reflect.DeepEqual(r.answers[0].Answer, want) || m.input.text != "" {
				t.Fatal(r.answers)
			}
		})
	}
}

func TestEscapePauseThenDetailDisarmDenySkipStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, now, s := gateFixture(t, "en")
		a := s.Approvals["z"]
		a.Effect = p.EffectUnknown
		s.Approvals[a.ID] = a
		s.Computer = &p.Computer{Active: true}
		m.Update(s)
		m.View()
		*now = now.Add(time.Second)
		press(m, tea.KeyEnter, false)
		press(m, 'o', true)
		if m.detail == nil || m.detail.item.ID != a.Item {
			t.Fatal("wrong detail target")
		}
		sendKey(t, m, tea.KeyEscape)
		if m.detail == nil || !m.gates.front().armed || len(r.pauses) != 1 || len(r.decisions) != 0 {
			t.Fatal("stopping control changed the detail or armed card")
		}
		s.Computer = &p.Computer{Paused: true}
		m.Update(s)
		press(m, tea.KeyEscape, false)
		if !strings.Contains(m.View().Content, "again to allow") {
			t.Fatal("closing detail also disarmed")
		}
		if press(m, tea.KeyEscape, false) != nil || strings.Contains(m.View().Content, "again to allow") {
			t.Fatal("disarming also answered")
		}
		sendKey(t, m, tea.KeyEscape)
		m.View()
		sendKey(t, m, tea.KeyEscape)
		if len(r.decisions) != 1 || r.decisions[0].Decision != p.DecisionDeny || len(r.answers) != 1 || !reflect.DeepEqual(r.answers[0].Answer, p.Answer{}) ||
			len(r.pauses) != 1 || !r.pauses[0].Paused || len(r.stops) != 0 {
			t.Fatalf("wrong Esc precedence: %+v", r)
		}
		if press(m, tea.KeyEscape, false) != nil || !strings.Contains(m.View().Content, "Stop this work?") {
			t.Fatal("Esc should ask before stopping")
		}
		sendKey(t, m, tea.KeyEnter)
		if len(r.stops) != 1 || r.stops[0].Turn != "t" {
			t.Fatal(r.stops)
		}
	})
}

func TestDenyUndelayedAndTypingSteersInsteadOfAllowing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _, s := gateFixture(t, "en")
		a := s.Approvals["z"]
		a.Effect = p.EffectIrreversible
		s.Approvals[a.ID] = a
		c := &composerPeer{}
		m.peer = c
		m.Update(s)
		m.View()
		m.Update(tea.PasteMsg{Content: "keep the files"})
		sendKey(t, m, tea.KeyEnter)
		if len(c.steer) != 1 || c.steer[0].Text != "keep the files" || len(r.decisions) != 0 {
			t.Fatal("steering treated as consent")
		}
		press(m, tea.KeyDown, false)
		sendKey(t, m, tea.KeyEnter)
		if len(r.decisions) != 1 || r.decisions[0].Decision != p.DecisionDeny {
			t.Fatal("deny delayed or incorrect")
		}
	})
}

func TestNewArrivalDoesNotPreemptQuestionOrInheritConsent(t *testing.T) {
	m, _, now, s := gateFixture(t, "en")
	a := s.Approvals["z"]
	delete(s.Approvals, a.ID)
	m.Update(s)
	m.View()
	a.Effect = p.EffectUnknown
	s.Approvals[a.ID] = a
	m.Update(s)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "╭─ Which style?") || !strings.Contains(got, "Waiting 1 / 2") {
		t.Fatal(got)
	}
	delete(s.Questions, "a")
	m.Update(s)
	m.View()
	*now = now.Add(time.Second)
	press(m, tea.KeyEnter, false)
	if !strings.Contains(m.View().Content, "again to allow") {
		t.Fatal("did not arm")
	}
	a.Revision++
	a.SHA256 = "replacement"
	s.Approvals[a.ID] = a
	m.Update(s)
	if press(m, tea.KeyEnter, false) != nil || strings.Contains(m.View().Content, "again to allow") {
		t.Fatal("the replacement inherited consent")
	}
}

func privateValueCardFixture(t *testing.T, lang string, size tea.WindowSizeMsg) (*Model, *gateRecorder) {
	t.Helper()
	m, r, _, s := gateFixture(t, lang)
	m.Update(size)
	q := s.Questions["a"]
	q.Choices, q.Private = nil, &p.PrivateAsk{For: p.PrivateServiceKey, Where: "notes.example"}
	s.Approvals, s.Questions[q.ID] = nil, q
	m.Update(s)
	m.View()
	return m, r
}

func privateValueType(m *Model, value string) {
	half := len(value) / 2
	for _, c := range value[:half] {
		m.Update(tea.KeyPressMsg{Code: c, Text: string(c)})
	}
	m.Update(tea.PasteMsg{Content: value[half:]})
}

func TestPrivateValueCardMasksAndSendsOnce(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 50, Height: 10}} {
			t.Run(fmt.Sprintf("%s-%dx%d", lang, size.Width, size.Height), func(t *testing.T) {
				m, r := privateValueCardFixture(t, lang, size)
				value := "pv" + rand.Text()
				privateValueType(m, value)
				g := m.gates.front()
				m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
				m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
				shown := ansi.Strip(m.View().Content)
				state := privateValueState(g)
				if want := (parts.PrivateValueState{Host: "notes.example", Purpose: g.q.Display.Doing, Length: len(value), CaretFromEnd: 2}); state != want {
					t.Fatalf("card state %+v, want %+v", state, want)
				}
				if strings.Contains(state.Host+state.Purpose, value[2:10]) || strings.Contains(shown, value[2:10]) {
					t.Fatal("the value reached the card")
				}
				if !reflect.DeepEqual(m.card(0), parts.PrivateValueCard(m.frame, state)) {
					t.Fatal("the card is not the designed part")
				}
				if x, y := parts.PrivateValueFieldCursor(m.frame, state); g.cursorX != x || g.cursorY != y {
					t.Fatalf("caret at %d,%d, the part says %d,%d", g.cursorX, g.cursorY, x, y)
				}
				m.saveDraft()
				drafts, err := os.ReadDir(m.options.DraftDir)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range drafts {
					data, err := os.ReadFile(filepath.Join(m.options.DraftDir, d.Name()))
					if err != nil || strings.Contains(string(data), value[2:10]) {
						t.Fatalf("draft %s holds the value: %v", d.Name(), err)
					}
				}
				if m.input.text != "" || strings.Contains(fmt.Sprintf("%+v", *undoOf(m)), value[2:10]) {
					t.Fatal("the value reached the composer or its undo history")
				}
				send := press(m, tea.KeyEnter, false)
				if send == nil {
					t.Fatal("Enter sent nothing")
				}
				m.Update(send())
				if len(r.answers) != 1 || r.answers[0].Private != value || !reflect.DeepEqual(r.answers[0].Answer, p.Answer{}) || r.answers[0].InputSource != "" {
					t.Fatalf("sent %+v", r.answers)
				}
				printed := ansi.Strip(m.View().Content) + strings.Join(privateValueLines(m.gates.lines), "\n")
				if strings.Contains(printed, value[2:10]) || m.gates.front() != nil {
					t.Fatal("the value is still on the screen or the card stayed")
				}
			})
		}
	}
}

func privateValueLines(lines map[p.ItemID]string) []string {
	var out []string
	for _, line := range lines {
		out = append(out, line)
	}
	return out
}
