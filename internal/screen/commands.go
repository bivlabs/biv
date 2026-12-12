package screen

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type CommandFlows struct {
	Resume, Export, Login, Logout, Limits func(*Model) tea.Cmd
}

type commandPeer interface {
	Initialized() p.InitializeResult
	SetLanguage(context.Context, p.SettingsLanguageParams) error
}

type commandState struct {
	peer     commandPeer
	selected int
	helpTop  int
}

type actionKind string

const (
	draftCleared  actionKind = "draft_cleared"
	stopRequested actionKind = "stop_requested"
	workStopped   actionKind = "stopped"
	workCompleted actionKind = "completed"
	workFailed    actionKind = "failed"
	detached      actionKind = "detached"
)

func (m *Model) commandList(prefix string) []parts.Command {
	return slices.DeleteFunc(parts.Commands(m.options.Language), func(c parts.Command) bool {
		return !strings.HasPrefix(c.Name, prefix)
	})
}

func slashInput(m *Model) bool {
	return m.composerFocused() && len(m.images) == 0 && strings.HasPrefix(m.input.text, "/") && !strings.Contains(m.input.text, "\n")
}

func (m *Model) commandKey(k tea.KeyPressMsg) (bool, tea.Cmd) {
	g := m.gates.front()
	if m.detail != nil || m.sending || m.reading || (g != nil && g.sending) {
		return false, nil
	}
	if k.String() == "ctrl+n" && k.IsRepeat {
		return true, nil
	}
	switch k.String() {
	case "ctrl+n":
		if len(m.images) != 0 {
			return true, nil
		}
		return true, m.runCommand("/new", "")
	}
	if !slashInput(m) {
		return false, nil
	}
	text := m.input.text
	word, arg := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		word, arg = text[:i], strings.TrimSpace(text[i:])
	}
	matches := m.commandList(word)
	if text != word {
		matches = slices.DeleteFunc(matches, func(c parts.Command) bool { return c.Name != word })
	}
	switch k.String() {
	case "up", "down":
		if k.String() == "up" {
			m.commands.selected--
		} else {
			m.commands.selected++
		}
		m.commands.selected = max(0, min(m.commands.selected, len(matches)-1))
	case "esc":
		clearDraft(m)
	case "enter":
		if k.IsRepeat {
			return true, nil
		}
		if len(matches) == 0 {
			m.notice = m.words("Unknown command. Type / to see the list.", "모르는 명령이에요. /를 입력해 목록을 확인해 주세요.")
			return true, nil
		}
		name := matches[min(m.commands.selected, len(matches)-1)].Name
		if arg != "" && (name != "/language" || (arg != "en" && arg != "ko")) {
			m.notice = m.words("Use ", "사용법: ") + name
			if name == "/language" {
				m.notice += " ko | en"
			}
			return true, nil
		}
		m.input = editor{}
		m.changed()
		return true, m.runCommand(name, arg)
	case "tab":
		if text == word && len(matches) > 0 {
			if name := matches[min(m.commands.selected, len(matches)-1)].Name; name != word {
				m.input = editor{}
				m.insert(name)
			}
		}
	default:
		return false, nil
	}
	return true, nil
}

type languageReply struct{ err error }

func (m *Model) runCommand(name, arg string) tea.Cmd {
	c := m.commands.peer
	var flow func(*Model) tea.Cmd
	switch name {
	case "/help":
		m.help, m.commands.helpTop = true, 0
	case "/quit":
		m.action, m.stopTarget = detached, ""
		m.frame.Full = false
		return tea.Quit
	case "/resume":
		flow = m.options.Flows.Resume
	case "/export":
		flow = m.options.Flows.Export
	case "/login":
		flow = m.options.Flows.Login
	case "/logout":
		flow = m.options.Flows.Logout
	case "/limits":
		flow = m.options.Flows.Limits
	case "/model":
		return planChoiceOpen(m)
	case "/stop":
		if id := currentTurnID(m); id != "" && m.gates.peer != nil {
			m.action, m.stopTarget, m.stopSession = stopRequested, id, m.state.Incarnation
			m.notice = m.words("Requested a stop. Waiting for the work to end.", "중단을 요청했어요. 작업이 끝나기를 기다려요.")
			return stopTurn(m.gates.peer, id)
		} else if id == "" {
			m.notice = m.words("No work is running.", "진행 중인 작업이 없어요.")
		} else {
			m.notice = m.words("Not connected yet.", "아직 연결되지 않았어요.")
		}
	case "/language":
		if arg == "" {
			current := m.words("English", "한국어")
			m.notice = m.words("Language: "+current+" · /language ko (한국어) · /language en", "언어: "+current+" · /language ko · /language en (English)")
		} else if c != nil {
			q := p.SettingsLanguageParams{RequestKey: rand.Text(), Language: arg}
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				return languageReply{c.SetLanguage(ctx, q)}
			}
		} else {
			m.notice = m.words("Not connected yet.", "아직 연결되지 않았어요.")
		}
	case "/new":
		if m.threads == nil {
			m.notice = m.words("Not connected yet.", "아직 연결되지 않았어요.")
		}
		return openConversation(m, name)
	}
	if flow != nil {
		return flow(m)
	}
	return nil
}

func observeStop(m *Model) {
	if m.stopTarget == "" {
		return
	}
	if m.stopSession != m.state.Incarnation {
		m.stopTarget = ""
		if m.action == stopRequested {
			m.action = ""
			m.notice = m.words("Couldn't confirm whether the work stopped.", "작업이 멈췄는지 확인하지 못했어요.")
		}
		return
	}
	last := m.state.LastTerminal
	if last.ID != m.stopTarget {
		return
	}
	switch last.State {
	case p.TurnStopped:
		if erasePreviewStopped(m, last.ID) || memoryListStopped(m, last.ID) {
			m.action = ""
			break
		}
		m.action, m.notice = workStopped, m.words("Stopped the work.", "작업을 멈췄어요.")
	case p.TurnCompleted:
		m.action, m.notice = workCompleted, m.words("The work finished before it could be stopped.", "작업을 멈추기 전에 이미 끝났어요.")
	case p.TurnFailed:
		m.action, m.notice = workFailed, m.words("The work ended with an error.", "오류로 작업이 끝났어요.")
	default:
		return
	}
	m.stopTarget = ""
}

func stopTurn(c gatePeer, id p.TurnID) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return stopReply{id, requestStop(ctx, c, id)}
	}
}

func requestStop(ctx context.Context, c gatePeer, id p.TurnID) error {
	_, err := c.StopTurn(ctx, p.TurnStopParams{Turn: id, RequestKey: rand.Text()})
	return err
}

type planChoiceView struct {
	open, reading, moved bool
	selected             int
	inEffect, said       string
	asked                uint64
}

type planChoicePeer interface {
	ThreadRoute(context.Context, p.ThreadRouteParams) (p.ThreadRouteResult, error)
}

type planChoiceReply struct {
	asked  uint64
	thread p.ThreadID
	plan   string
	result p.ThreadRouteResult
	err    error
}

var (
	planChoicePlans     = [...]string{p.RoutePlanAuto, p.RoutePlanChatGPT, p.RoutePlanClaude}
	planChoiceProviders = [...]string{"", "openai", "anthropic"}
)

func init() {
	register(feature{
		name: "plan-choice", rank: 30,
		message:  planChoiceMessage,
		cardOpen: func(m *Model) bool { return slot[planChoiceView](m).open },
		cardKey:  planChoiceKey,
		card:     func(m *Model, _ int) []string { return parts.PlanChoiceCard(m.frame, planChoiceState(m)) },
	})
}

func planChoiceOpen(m *Model) tea.Cmd {
	peer, ok := m.threads.(planChoicePeer)
	if !ok || m.options.Thread == "" {
		m.notice = m.words("Not connected yet.", "아직 연결되지 않았어요.")
		return nil
	}
	s := slot[planChoiceView](m)
	*s = planChoiceView{open: true, reading: true, asked: s.asked + 1}
	return planChoiceCall(peer, s.asked, m.options.Thread, "")
}

func planChoiceCall(peer planChoicePeer, asked uint64, thread p.ThreadID, plan string) tea.Cmd {
	q := p.ThreadRouteParams{Thread: thread, Plan: plan}
	if plan != "" {
		q.RequestKey = rand.Text()
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := peer.ThreadRoute(ctx, q)
		return planChoiceReply{asked: asked, thread: thread, plan: plan, result: result, err: err}
	}
}

func planChoiceState(m *Model) parts.PlanChoiceState {
	s := slot[planChoiceView](m)
	return parts.PlanChoiceState{Selected: s.selected, InEffect: s.inEffect, Reading: s.reading, SignedIn: planChoiceSignedIn(m),
		LastAnswered: planChoiceAnswered(m), Running: m.activeTurn() != nil}
}

func planChoiceSignedIn(m *Model) map[string]bool {
	signedIn := map[string]bool{}
	for _, a := range m.providers() {
		if a.State == p.SignedIn && !expiredSignIn(a, m.now()) {
			signedIn[a.Provider] = true
		}
	}
	return signedIn
}

func planChoiceAnswered(m *Model) string {
	if plan := m.state.Answered[m.options.Thread]; plan != "" {
		return plan
	}
	if m.history.Thread.ID == m.options.Thread {
		for i := len(m.history.Turns) - 1; i >= 0; i-- {
			if plan := m.history.Turns[i].Provider; plan != "" {
				return plan
			}
		}
	}
	return ""
}

func planChoiceKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	s := slot[planChoiceView](m)
	switch k.String() {
	case "up", "down":
		s.moved = true
		if k.String() == "up" {
			s.selected = max(0, s.selected-1)
		} else {
			s.selected = min(len(planChoicePlans)-1, s.selected+1)
		}
	case "esc":
		s.open = false
	case "enter":
		if k.IsRepeat {
			return nil
		}
		s.open = false
		if provider := planChoiceProviders[s.selected]; provider != "" && !planChoiceSignedIn(m)[provider] {
			if m.options.Flows.Login == nil {
				m.notice = fmt.Sprintf(m.frame.Copy.PlanChoice.SignInNeeded, planChoiceName(planChoicePlans[s.selected]))
				return nil
			}
			cmd := m.options.Flows.Login(m)
			m.accounts.claude = provider == "anthropic"
			return cmd
		}
		peer, ok := m.threads.(planChoicePeer)
		if !ok {
			s.said, m.notice = "Failed", m.frame.Copy.PlanChoice.Failed
			return nil
		}
		s.asked++
		return planChoiceCall(peer, s.asked, m.options.Thread, planChoicePlans[s.selected])
	}
	return nil
}

func planChoiceMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(planChoiceReply)
	if !ok {
		return false, nil
	}
	s := slot[planChoiceView](m)
	if r.asked != s.asked || r.thread != m.options.Thread {
		return true, nil
	}
	if r.plan == "" {
		s.reading = false
		if r.err == nil {
			s.inEffect = r.result.Plan
			if i := slices.Index(planChoicePlans[:], r.result.Plan); i >= 0 && !s.moved {
				s.selected = i
			}
		}
		return true, nil
	}
	if r.err == nil {
		s.inEffect = r.result.Plan
	}
	s.said = planChoiceSay(r)
	c, name := m.frame.Copy.PlanChoice, planChoiceName(r.plan)
	m.notice = map[string]string{"Changed": fmt.Sprintf(c.Changed, name), "ChangedAuto": c.ChangedAuto, "Unchanged": c.Unchanged,
		"SignInNeeded": fmt.Sprintf(c.SignInNeeded, name), "PlanStopped": fmt.Sprintf(c.PlanStopped, name),
		"Unavailable": c.Unavailable, "Failed": c.Failed}[s.said]
	return true, nil
}

func planChoiceSay(r planChoiceReply) string {
	switch {
	case r.err != nil:
		return "Failed"
	case r.result.Result == p.RouteChanged && r.plan == p.RoutePlanAuto:
		return "ChangedAuto"
	case r.result.Result == p.RouteChanged:
		return "Changed"
	case r.result.Result == p.RouteUnchanged:
		return "Unchanged"
	case r.result.Reason == p.RouteSignInNeeded:
		return "SignInNeeded"
	case r.result.Reason == p.RoutePlanStopped:
		return "PlanStopped"
	case r.result.Reason == p.RouteUnavailableHere:
		return "Unavailable"
	}
	return "Failed"
}

func planChoiceName(plan string) string {
	return signIn{claude: plan == p.RoutePlanClaude}.plan()
}

func bindCommandFlows(m *Model) {
	f := &m.options.Flows
	if f.Resume == nil {
		f.Resume = func(m *Model) tea.Cmd { return openConversation(m, "/resume") }
	}
	if f.Export == nil {
		f.Export = func(m *Model) tea.Cmd { return openConversation(m, "/export") }
	}
	if m.options.Connection == nil {
		return
	}
	if f.Limits == nil {
		f.Limits = func(m *Model) tea.Cmd { m.OpenLimits(); return tea.Batch(m.motionTick(), usedPlanAsk(m)) }
	}
	if m.options.ManagementCapability != "" {
		if f.Login == nil {
			f.Login = func(m *Model) tea.Cmd { return openAccountPicker(m, false) }
		}
		if f.Logout == nil {
			f.Logout = func(m *Model) tea.Cmd { return openAccountPicker(m, true) }
		}
	}
}
