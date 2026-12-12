package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

type commandRecorder struct {
	historyPeer
	composerPeer
	threads []p.ThreadStartParams
	langs   []p.SettingsLanguageParams
}

func (c *commandRecorder) SetLanguage(_ context.Context, q p.SettingsLanguageParams) error {
	c.langs = append(c.langs, q)
	return nil
}

func (c *commandRecorder) StartThread(_ context.Context, q p.ThreadStartParams) (p.ThreadResult, error) {
	c.threads = append(c.threads, q)
	return p.ThreadResult{Thread: p.Thread{ID: "fresh", Workspace: q.Workspace}}, nil
}

func typeKeys(m *Model, text string) {
	for _, r := range text {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestClearStopDetachAreDistinct(t *testing.T) {
	fresh := func(t *testing.T, lang string, active bool) (*Model, *gateRecorder, view.State) {
		t.Helper()
		m, peer, _, _ := gateFixture(t, lang)
		m.options.Zone = time.UTC
		snap := &p.Snapshot{}
		if active {
			snap.Running = []p.Turn{{ID: "target", Thread: m.options.Thread, State: p.TurnRunning}}
		}
		var s view.State
		if err := s.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "one", Snapshot: snap}); err != nil {
			t.Fatal(err)
		}
		m.Update(s)
		return m, peer, s
	}
	t.Run("clear-save-failure", func(t *testing.T) {
		m, peer, _ := fresh(t, "en", false)
		typeKeys(m, "keep")
		m.images = []attachment{{data: []byte{1}}}
		m.draftPath = m.options.DraftDir
		if cmd := press(m, tea.KeyEscape, false); cmd != nil || m.action == draftCleared || m.notice == "" || m.input.text != "keep" || len(m.images) != 1 || len(peer.stops) != 0 {
			t.Fatal("failed clear claimed success or discarded the pending draft")
		}
	})
	for _, lang := range []string{"en", "ko"} {
		t.Run("clear/"+lang, func(t *testing.T) {
			m, peer, _ := fresh(t, lang, false)
			m.Update(tea.PasteMsg{Content: "초안\nA"})
			m.peer = &composerPeer{}
			image := []byte{1, 2, 3}
			m.Update(clipboardResult{data: image})
			if cmd := press(m, 'n', true); cmd != nil || m.input.text != "초안\nA" || len(m.images) != 1 || !slices.Equal(m.images[0].data, image) {
				t.Fatal("new conversation discarded a draft or attachment")
			}
			cmd := press(m, tea.KeyEscape, false)
			if cmd != nil || m.input.text != "" || len(m.images) != 0 || len(peer.stops) != 0 || m.action != draftCleared || m.notice == "" {
				t.Fatalf("clear: cmd=%t draft=%q images=%d stops=%d action=%q", cmd != nil, m.input.text, len(m.images), len(peer.stops), m.action)
			}
			checkGolden(t, "draft-cleared-"+lang+"-80x24", ansi.Strip(m.View().Content))
		})
		t.Run("detach/"+lang, func(t *testing.T) {
			m, peer, _ := fresh(t, lang, true)
			typeKeys(m, "/quit")
			requireQuit(t, press(m, tea.KeyEnter, false))
			v := m.View()
			if m.input.text != "" || len(m.images) != 0 || len(peer.stops) != 0 || currentTurnID(m) != "target" || m.action != detached || v.AltScreen {
				t.Fatalf("detach: draft=%q images=%d stops=%d active=%s action=%q alt=%t", m.input.text, len(m.images), len(peer.stops), currentTurnID(m), m.action, v.AltScreen)
			}
			checkGolden(t, "detached-"+lang+"-80x24", ansi.Strip(v.Content))
		})
	}
	for _, tc := range []struct {
		name   string
		state  p.TurnState
		result actionKind
	}{
		{"ack-only", "", stopRequested},
		{"stopped", p.TurnStopped, workStopped},
		{"completed-before-ack", p.TurnCompleted, workCompleted},
		{"failed", p.TurnFailed, workFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, peer, s := fresh(t, "en", true)
			typeKeys(m, "/stop")
			req := press(m, tea.KeyEnter, false)
			if req == nil {
				t.Fatal("missing stop call")
			}
			ack := req()
			if _, ok := ack.(stopReply); !ok || len(peer.stops) != 1 || peer.stops[0].Turn != "target" {
				t.Fatalf("stop: reply=%T calls=%v", ack, peer.stops)
			}
			if tc.state != p.TurnCompleted {
				m.Update(ack)
			}
			complete := func(id p.TurnID, state p.TurnState) {
				t.Helper()
				payload, err := json.Marshal(p.TurnChanged{Change: p.Change{Seq: s.Seq + 1}, Turn: p.Turn{ID: id, Thread: m.options.Thread, State: state}})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Apply(p.Message{Method: "turn/completed", Params: payload}); err != nil {
					t.Fatal(err)
				}
				if _, next := m.Update(s); next != nil {
					t.Fatal("terminal observation issued a command instead of staying attached")
				}
			}
			complete("other", p.TurnStopped)
			if m.action != stopRequested || m.notice == "" || currentTurnID(m) != "target" {
				t.Fatalf("ack or unrelated stop ended target: %q", m.action)
			}
			if tc.state != "" {
				m.Update(tea.PasteMsg{Content: "next"})
				m.peer = &composerPeer{}
				m.Update(clipboardResult{data: []byte{4, 5}})
				complete("target", tc.state)
				if tc.state == p.TurnCompleted {
					m.Update(ack)
				}
				if m.input.text != "next" || len(m.images) != 1 || !slices.Equal(m.images[0].data, []byte{4, 5}) || currentTurnID(m) != "" {
					t.Fatal("terminal observation changed the draft or retained the target")
				}
			} else if m.input.text != "" || len(m.images) != 0 {
				t.Fatal("acknowledgement changed draft or attachments")
			}
			if m.action != tc.result || m.notice == "" || len(peer.stops) != 1 {
				t.Fatalf("got action %q, want %q, calls=%d", m.action, tc.result, len(peer.stops))
			}
		})
	}
}

func TestCommandDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, g, _, state := gateFixture(t, "en")
		state.Approvals, state.Questions = nil, nil
		m.Update(state)
		c := &commandRecorder{}
		m.peer, m.commands.peer, m.threads = c, c, c
		var opened []string
		open := func(name string) func(*Model) tea.Cmd {
			return func(*Model) tea.Cmd { opened = append(opened, name); return nil }
		}
		m.options.Flows = CommandFlows{Resume: open("resume"), Login: open("login"), Logout: open("logout"), Limits: open("limits"), Export: open("export")}
		for _, name := range []string{"resume", "login", "logout", "limits", "export"} {
			typeKeys(m, "/"+name)
			if press(m, tea.KeyEnter, false) != nil || !slices.Equal(opened, []string{name}) || m.input.text != "" {
				t.Fatalf("/%s dispatched %v; draft %q", name, opened, m.input.text)
			}
			opened = nil
		}
		typeKeys(m, "/stop")
		sendKey(t, m, tea.KeyEnter)
		if len(g.stops) != 1 || g.stops[0].Turn != "t" || g.stops[0].RequestKey == "" {
			t.Fatal(g.stops)
		}
		for _, lang := range []string{"ko", "en"} {
			typeKeys(m, "/language "+lang)
			sendKey(t, m, tea.KeyEnter)
		}
		if len(c.langs) != 2 || c.langs[0].Language != "ko" || c.langs[1].Language != "en" || c.langs[0].RequestKey == "" || c.langs[1].RequestKey == "" || c.langs[0].RequestKey == c.langs[1].RequestKey {
			t.Fatal(c.langs)
		}
		typeKeys(m, "/help")
		press(m, tea.KeyEnter, false)
		if !strings.Contains(ansi.Strip(m.View().Content), "Shift+Enter") {
			t.Fatal("missing help")
		}
		press(m, tea.KeyEscape, false)
		typeKeys(m, "/new")
		sendKey(t, m, tea.KeyEnter)
		if len(c.threads) != 1 || c.threads[0].RequestKey == "" || c.threads[0].Workspace != "bookshop" || m.options.Thread != "fresh" || len(m.state.Order) != 0 {
			t.Fatal(c.threads, m.options.Thread, m.state.Order)
		}
		typeKeys(m, "/quit")
		cmd := press(m, tea.KeyEnter, false)
		if cmd == nil {
			t.Fatal("no quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok || len(g.stops) != 1 || len(c.start)+len(c.steer) != 0 {
			t.Fatal("quit stopped work or a command was sent as text")
		}
	})
}

func TestCompletionFiltersBeforeEnter(t *testing.T) {
	m, c := composeScreen(t)
	var opened []string
	m.options.Flows.Logout = func(*Model) tea.Cmd { opened = append(opened, "logout"); return nil }
	typeKeys(m, "/log")
	press(m, tea.KeyDown, false)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "› /logout") || strings.Contains(got, "/new") {
		t.Fatal(got)
	}
	press(m, tea.KeyEnter, false)
	if !slices.Equal(opened, []string{"logout"}) {
		t.Fatal(opened)
	}
	for _, invalid := range []string{"/nothing", "/language es", "/stop later", "/lo account"} {
		typeKeys(m, invalid)
		if press(m, tea.KeyEnter, false) != nil || m.input.text != invalid || m.notice == "" || strings.Contains(m.notice, "\n") || len(c.start)+len(c.steer) != 0 {
			t.Fatal(invalid, m.notice, m.input.text)
		}
		press(m, tea.KeyEscape, false)
	}
}

func TestTabFinishesTheHighlightedCommand(t *testing.T) {
	m, c := composeScreen(t)
	var opened []string
	m.options.Flows.Logout = func(*Model) tea.Cmd { opened = append(opened, "logout"); return nil }
	typeKeys(m, "/log")
	press(m, tea.KeyDown, false)
	if press(m, tea.KeyTab, false) != nil || m.input.text != "/logout" || len(opened) != 0 {
		t.Fatalf("draft %q, opened %v", m.input.text, opened)
	}
	press(m, tea.KeyEnter, false)
	if !slices.Equal(opened, []string{"logout"}) {
		t.Fatal(opened)
	}
	for _, kept := range []string{"/nothing", "/language ko"} {
		typeKeys(m, kept)
		if press(m, tea.KeyTab, false) != nil || m.input.text != kept || len(c.start)+len(c.steer) != 0 {
			t.Fatal(kept, m.input.text)
		}
		press(m, tea.KeyEscape, false)
	}
}

func TestTinyGateOwnsVisibleKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, g, _, state := gateFixture(t, "en")
		typeKeys(m, "?")
		m.Update(state)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 13})
		m.View()
		typeKeys(m, "?")
		sendKey(t, m, tea.KeyEnter)
		m.View()
		press(m, tea.KeyDown, false)
		sendKey(t, m, tea.KeyEnter)
		if len(g.decisions) != 1 || len(g.answers) != 1 || !slices.Equal(g.answers[0].Answer.Choices, []string{"night"}) {
			t.Fatal(g.decisions, g.answers)
		}
	})
}

func TestLanguageChangesAtBoundary(t *testing.T) {
	m, _ := composeScreen(t)
	s := view.State{ActiveTurns: map[p.TurnID]p.Turn{"a": {ID: "a", Thread: m.options.Thread}}}
	if err := s.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "engine", Snapshot: &p.Snapshot{Running: []p.Turn{s.ActiveTurns["a"]}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(p.Message{Method: "settings/updated", Params: []byte(`{"seq":1,"language":"ko"}`)}); err != nil {
		t.Fatal(err)
	}
	m.Update(s)
	if m.frame.Copy.Help != "Help" {
		t.Fatal("changed mid-turn")
	}
	s.ActiveTurns = nil
	m.Update(s)
	if m.frame.Copy.Help != "도움말" {
		t.Fatal("did not adopt the engine setting")
	}
}

func TestTinyDraftDoesNotInterceptTheGate(t *testing.T) {
	m, g, _, state := gateFixture(t, "en")
	typeKeys(m, "/sto")
	m.Update(state)
	m.Update(tea.WindowSizeMsg{Width: 52, Height: 12})
	m.View()
	sendKey(t, m, tea.KeyEnter)
	if len(g.decisions) != 1 || m.input.text != "/sto" || len(g.stops) != 0 {
		t.Fatal(g.decisions, m.input.text, g.stops)
	}
}

func TestNewConversationDoesNotReplayPreviousItems(t *testing.T) {
	m, _ := composeScreen(t)
	old := p.Turn{ID: "old", Thread: m.options.Thread, Items: []p.Item{{ID: "one", Turn: "old"}}}
	fresh := p.Turn{ID: "new", Thread: "fresh", Items: []p.Item{{ID: "two", Turn: "new"}}}
	var s view.State
	if err := s.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "one", Snapshot: &p.Snapshot{Running: []p.Turn{old, fresh}}}); err != nil {
		t.Fatal(err)
	}
	m.Update(s)
	m.threads = &commandRecorder{}
	finishKey(t, m, 'n', true)
	if err := s.Apply(p.Message{Method: "turn/completed", Params: []byte(`{"seq":1,"turn":{"id":"old","thread":"../opaque/thread"}}`)}); err != nil {
		t.Fatal(err)
	}
	m.Update(s)
	if !slices.Equal(m.state.Order, []p.ItemID{"two"}) || !slices.Equal(s.Order, []p.ItemID{"one", "two"}) {
		t.Fatal(m.state.Order, s.Order)
	}
}

func TestLimitsCommandAndTinyGateShareFocus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, gates, _, state := gateFixture(t, "en")
		m.options.Connection = &conn.Client{}
		bindCommandFlows(m)
		typeKeys(m, "/lim")
		press(m, tea.KeyEnter, false)
		if !limitsOpen(m) || !m.View().AltScreen || !strings.Contains(m.View().Content, m.frame.Copy.Usage.Title) {
			t.Fatal("/limits completion did not open the plan overlay")
		}
		m.Update(state)
		m.Update(tea.PasteMsg{Content: "hidden paste"})
		if m.gates.front().shown || m.input.text != "" {
			t.Fatal("an obscured gate or composer accepted input")
		}
		m.Update(tea.WindowSizeMsg{Width: 52, Height: 12})
		m.View()
		sendKey(t, m, tea.KeyEnter)
		if len(gates.decisions) != 1 {
			t.Fatal("the visible tiny gate did not own Enter")
		}
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		press(m, tea.KeyEscape, false)
		if limitsOpen(m) || m.gates.front() == nil || len(gates.answers) != 0 {
			t.Fatal("closing limits also acted on the next gate")
		}
	})
}

type planChoiceFake struct {
	historyPeer
	asked   []p.ThreadRouteParams
	answers map[string]p.ThreadRouteResult
	err     error
}

func (f *planChoiceFake) ThreadRoute(_ context.Context, q p.ThreadRouteParams) (p.ThreadRouteResult, error) {
	f.asked = append(f.asked, q)
	return f.answers[q.Plan], f.err
}

func planChoiceModel(t *testing.T, lang string, claude p.SignIn) (*Model, *planChoiceFake) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Workspace: "bookshop", Thread: "thread", Language: lang, DraftDir: t.TempDir()}, nil)
	m.now = func() time.Time { return time.Unix(4000, 0).UTC() }
	fake := &planChoiceFake{answers: map[string]p.ThreadRouteResult{"": {Plan: p.RoutePlanAuto}}}
	m.threads = fake
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(view.State{Incarnation: "one", Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: claude}}})
	return m, fake
}

func planChoiceRun(m *Model, cmd tea.Cmd) {
	if cmd != nil {
		m.Update(cmd())
	}
}

func planChoiceOpenCard(t *testing.T, m *Model) {
	t.Helper()
	typeKeys(m, "/model")
	planChoiceRun(m, press(m, tea.KeyEnter, false))
	if f := openCard(m); f == nil || f.name != "plan-choice" {
		t.Fatal("/model did not open the plan chooser")
	}
}

func TestPlanChoiceOpensWithOneRead(t *testing.T) {
	m, fake := planChoiceModel(t, "en", p.SignedIn)
	fake.answers[""] = p.ThreadRouteResult{Plan: p.RoutePlanClaude}
	typeKeys(m, "/model")
	cmd := press(m, tea.KeyEnter, false)
	if s := planChoiceState(m); !s.Reading || s.InEffect != "" {
		t.Fatalf("before the read: %+v", s)
	}
	planChoiceRun(m, cmd)
	if len(fake.asked) != 1 || fake.asked[0] != (p.ThreadRouteParams{Thread: "thread"}) {
		t.Fatalf("the open asked %+v", fake.asked)
	}
	s := planChoiceState(m)
	if s.Reading || s.InEffect != p.RoutePlanClaude || s.Selected != 2 || !s.SignedIn["openai"] || !s.SignedIn["anthropic"] {
		t.Fatalf("after the read: %+v", s)
	}
}

func TestPlanChoiceEnterSendsThePlan(t *testing.T) {
	for _, tc := range []struct {
		downs      int
		plan, said string
	}{
		{0, p.RoutePlanAuto, "ChangedAuto"},
		{1, p.RoutePlanChatGPT, "Changed"},
		{2, p.RoutePlanClaude, "Changed"},
	} {
		t.Run(tc.plan, func(t *testing.T) {
			m, fake := planChoiceModel(t, "ko", p.SignedIn)
			fake.answers[tc.plan] = p.ThreadRouteResult{Plan: tc.plan, Result: p.RouteChanged}
			planChoiceOpenCard(t, m)
			for range tc.downs {
				press(m, tea.KeyDown, false)
			}
			cmd := press(m, tea.KeyEnter, false)
			if openCard(m) != nil {
				t.Fatal("Enter left the card open")
			}
			planChoiceRun(m, cmd)
			last := fake.asked[len(fake.asked)-1]
			if len(fake.asked) != 2 || last.Plan != tc.plan || last.Thread != "thread" || last.RequestKey == "" {
				t.Fatalf("sent %+v", fake.asked)
			}
			s := slot[planChoiceView](m)
			want := m.frame.Copy.PlanChoice.ChangedAuto
			if tc.said == "Changed" {
				want = fmt.Sprintf(m.frame.Copy.PlanChoice.Changed, planChoiceName(tc.plan))
			}
			if s.said != tc.said || m.notice != want || s.inEffect != tc.plan {
				t.Fatalf("said %q, notice %q, in effect %q", s.said, m.notice, s.inEffect)
			}
		})
	}
}

func TestPlanChoiceEscSendsNothing(t *testing.T) {
	m, fake := planChoiceModel(t, "en", p.SignedIn)
	planChoiceOpenCard(t, m)
	press(m, tea.KeyDown, false)
	if cmd := press(m, tea.KeyEscape, false); cmd != nil || openCard(m) != nil || len(fake.asked) != 1 {
		t.Fatalf("Esc: cmd=%t open=%t asked=%+v", cmd != nil, openCard(m) != nil, fake.asked)
	}
}

func TestPlanChoiceSignedOutPlanLeadsToLogin(t *testing.T) {
	m, fake := planChoiceModel(t, "en", p.SignedOut)
	m.options.Flows.Login = func(m *Model) tea.Cmd { return openAccountPicker(m, false) }
	planChoiceOpenCard(t, m)
	press(m, tea.KeyDown, false)
	press(m, tea.KeyDown, false)
	planChoiceRun(m, press(m, tea.KeyEnter, false))
	if len(fake.asked) != 1 || m.accounts.phase != choosePlan || !m.accounts.claude || openCard(m) != nil {
		t.Fatalf("asked=%+v phase=%d claude=%t", fake.asked, m.accounts.phase, m.accounts.claude)
	}
}

func TestPlanChoiceAnswers(t *testing.T) {
	failed := errors.New("connection lost")
	for _, tc := range []struct {
		result p.ThreadRouteResult
		err    error
		said   string
	}{
		{p.ThreadRouteResult{Plan: p.RoutePlanClaude, Result: p.RouteUnchanged}, nil, "Unchanged"},
		{p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteRefused, Reason: p.RouteSignInNeeded}, nil, "SignInNeeded"},
		{p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteRefused, Reason: p.RoutePlanStopped}, nil, "PlanStopped"},
		{p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteRefused, Reason: p.RouteUnavailableHere}, nil, "Unavailable"},
		{p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteRefused, Reason: "not_on_routes"}, nil, "Failed"},
		{p.ThreadRouteResult{}, failed, "Failed"},
	} {
		t.Run(tc.said+"/"+tc.result.Reason, func(t *testing.T) {
			m, fake := planChoiceModel(t, "en", p.SignedIn)
			fake.answers[p.RoutePlanClaude] = tc.result
			planChoiceOpenCard(t, m)
			press(m, tea.KeyDown, false)
			press(m, tea.KeyDown, false)
			cmd := press(m, tea.KeyEnter, false)
			fake.err = tc.err
			planChoiceRun(m, cmd)
			c := m.frame.Copy.PlanChoice
			want := map[string]string{"Unchanged": c.Unchanged, "SignInNeeded": fmt.Sprintf(c.SignInNeeded, "Claude"),
				"PlanStopped": fmt.Sprintf(c.PlanStopped, "Claude"), "Unavailable": c.Unavailable, "Failed": c.Failed}[tc.said]
			if s := slot[planChoiceView](m); s.said != tc.said || m.notice != want {
				t.Fatalf("said %q, notice %q", s.said, m.notice)
			}
		})
	}
	t.Run("stale", func(t *testing.T) {
		m, _ := planChoiceModel(t, "en", p.SignedIn)
		planChoiceOpenCard(t, m)
		m.notice = ""
		m.Update(planChoiceReply{asked: 0, thread: "thread", plan: p.RoutePlanClaude, result: p.ThreadRouteResult{Result: p.RouteChanged}})
		if m.notice != "" || slot[planChoiceView](m).said != "" {
			t.Fatal("an older reply spoke")
		}
	})
}

func TestPlanChoiceWhileWorkingAndWhoAnswered(t *testing.T) {
	m, fake := planChoiceModel(t, "en", p.SignedIn)
	m.history = p.ThreadReadResult{Thread: p.Thread{ID: "thread"}, Turns: []p.Turn{{ID: "t1", Provider: "openai"}, {ID: "t2", Provider: "anthropic"}, {ID: "t3"}}}
	if got := planChoiceState(m).LastAnswered; got != "anthropic" {
		t.Fatalf("from the conversation read: %q", got)
	}
	m.Update(view.State{Incarnation: "one", Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}},
		Answered:    map[p.ThreadID]string{"thread": "openai"},
		ActiveTurns: map[p.TurnID]p.Turn{"t4": {ID: "t4", Thread: "thread", State: p.TurnRunning, Provider: "openai"}}})
	planChoiceOpenCard(t, m)
	if s := planChoiceState(m); !s.Running || s.LastAnswered != "openai" {
		t.Fatalf("while working: %+v", s)
	}
	press(m, tea.KeyDown, false)
	press(m, tea.KeyDown, false)
	planChoiceRun(m, press(m, tea.KeyEnter, false))
	if len(fake.asked) != 2 || fake.asked[1].Plan != p.RoutePlanClaude || m.activeTurn() == nil {
		t.Fatalf("a choice while working: %+v", fake.asked)
	}
}
