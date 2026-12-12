package screen

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/folder"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type Options struct {
	Workspace, Language string
	Resume              bool
	RedirectedFromHome  bool
	Thread              p.ThreadID
	Connection          *conn.Client
	Flows               CommandFlows
	SkillsOff           func() (*p.TurnOptions, error)
	DraftDir            string
	Clock               func() time.Time
	Zone                *time.Location

	ManagementCapability string
	Learn                MemoryLearner
	Skills               func(context.Context, string) ([]PackSkill, error)

	StartNotes []activation.Note
	Computer   ComputerHost

	ExecutionPath *string
}

type ItemRenderer func(p.Item, parts.Layout, theme.Theme) string

type Model struct {
	options Options
	state   view.State
	frame   parts.Frame
	profile colorprofile.Profile
	dark    bool
	render  ItemRenderer

	headerPrinted bool
	startNotes    []activation.Note
	printed       map[p.ItemID]bool
	printedRow    map[p.ItemID]bool
	printQueue    []string
	printing      bool
	scroll        int
	focus         p.ItemID
	detail        *detailView
	composer
	accounts signIn
	recovery
	commands      commandState
	exit          exitState
	gates         gateSlot
	features      []feature
	slots         map[any]any
	now           func() time.Time
	plan          planWatch
	tickPending   bool
	motionPending bool
	spin          int
	conversations
}

func New(options Options, render ItemRenderer) *Model {
	if options.Zone == nil {
		options.Zone = time.Local
	}
	if options.Clock == nil {
		options.Clock = time.Now
	}
	if options.Connection != nil {
		if lang := options.Connection.Initialized().Language; lang != "" {
			options.Language = lang
		}
	}
	words := parts.Words(options.Language)
	m := &Model{
		options: options, render: render, printed: make(map[p.ItemID]bool), printedRow: make(map[p.ItemID]bool), startNotes: options.StartNotes,
		dark: true, profile: colorprofile.TrueColor,
		frame: parts.Frame{Copy: words, Full: os.Getenv("BIV_SCREEN") == "full", Theme: theme.Resolve(colorprofile.TrueColor, true)},
		now:   options.Clock, features: slices.Clone(registered),
	}
	if render == nil {
		m.render = func(i p.Item, l parts.Layout, t theme.Theme) string {
			c := m.options.Connection
			return items.Renderer{Evidence: m.frame.Copy.Evidence, Plan: m.frame.Copy.Plan, Quiet: m.frame.Copy.Quiet, Route: m.frame.Copy.RouteReport, Copy: m.frame.Copy,
				Language: m.options.Language, Now: m.now(), Spin: m.spin, Open: c != nil && c.PreviewAvailable()}.Render(i, l, t)
		}
	}
	bindCommandFlows(m)
	m.initComposer()
	m.folder = options.Workspace
	m.frame.Folder = folder.Scan(options.Workspace)
	if options.Connection != nil {
		m.gates.peer, m.commands.peer = options.Connection, options.Connection
		m.threads, m.plan.peer = options.Connection, options.Connection
	}
	return m
}

func (m *Model) Init() tea.Cmd {
	if m.options.Thread != "" && m.threads != nil && m.history.Thread.ID == "" {
		m.list = &conversationList{}
		return tea.Batch(tea.RequestBackgroundColor, nextEvent(m.options.Connection), conversationCall(m, "open", m.options.Thread))
	}
	return tea.Batch(tea.RequestBackgroundColor, nextEvent(m.options.Connection))
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var timer tea.Cmd
	switch v := msg.(type) {
	case conn.Event:
		return connectionEvent(m, v)
	case view.State:
		if m.state.Incarnation != v.Incarnation {
			m.waitingSince = nil
			m.accounts = signIn{}
			m.gates = gateSlot{peer: m.gates.peer}
			m.closeDetail()
			m.focus = ""
		}
		previous := currentTurnID(m)
		m.live = v
		m.state = project(m, v)
		synced := featureSynced(m)
		if cmd := finishExit(m); cmd != nil {
			return m, tea.Batch(cmd, synced)
		}
		language := v.Language
		if language == "" && m.commands.peer != nil {
			language = m.commands.peer.Initialized().Language
		}
		current := currentTurnID(m)
		atBoundary := current == "" || (previous != "" && current != previous)
		if atBoundary && (language == "ko" || language == "en") && language != m.options.Language {
			m.options.Language, m.frame.Copy = language, parts.Words(language)
		}
		m.syncGates()
		settleFirstRow(m, previous, current)
		plan := m.plan.watch(v, m.providers(), m.now(), current != "", previous != "" && current == "")
		timer = tea.Batch(m.elapsedTick(), m.motionTick(), m.syncAccounts(), plan, synced)
		if i, ok := m.state.Items[m.focus]; !ok || items.Hidden(i) || runs(m).folded[m.focus] {
			m.focus = ""
		}
		if cmd := m.refreshDetail(); cmd != nil {
			return m, tea.Batch(cmd, timer)
		}
	case elapsedTick:
		m.tickPending = false
		return m, tea.Batch(m.syncAccounts(), m.elapsedTick())
	case planTick:
		read := m.plan.ticked(v, m.providers(), m.activeTurn() != nil)
		return m, tea.Batch(read, m.motionTick())
	case planRead:
		m.plan.asking = false
		if v.err == nil {
			m.plan.record(v.result.Windows, m.now(), true)
			m.plan.forgetSignedOut(m.providers())
		}
	case motionTick:
		m.motionPending = false
		m.spin++
		return m, m.motionTick()
	case languageReply:
		if v.err != nil {
			m.notice = m.words("Couldn’t change the language.", "언어를 바꾸지 못했어요.")
		}
	case clipboardResult:
		m.acceptClipboard(v)
	case submitResult:
		m.finishSubmit(v)
		timer = featureSubmitted(m, v)
	case gateReply:
		m.gateReply(v)
	case accountReply:
		return m, tea.Batch(m.accountReply(v), m.elapsedTick())
	case addressCopyResult:
		m.accounts.copied(v)
	case conversationReply:
		acceptConversation(m, v)
		timer = tea.Batch(m.elapsedTick(), m.motionTick(), memoryLearnSwitched(m), leaveSwitched(m), computerHostCheck(m))
	case stopReply:
		if v.err != nil && v.turn == currentTurnID(m) {
			m.notice = m.frame.Copy.StopFailed
		}
	case exitExpired:
		if v == m.exit.generation {
			m.exit.armed = false
		}
		return m, nil
	case exitReply:
		if v.wait != m.exit.wait {
			return m, nil
		}
		if v.err != nil {
			endExit(m, true)
			return m, nil
		}
		v.wait.unacknowledged--
		return m, finishExit(m)
	case tea.PasteMsg:
		m.historyBlocked = false
		m.exit.armed, m.exit.failed = false, false
		if m.accountModal() || m.help || (openView(m) != nil && m.frame.Size != parts.Tiny) {
			return m, nil
		}
		if m.list != nil && m.frame.Size != parts.Tiny {
			m.list.typeText(v.Content)
			return m, conversationSearchAsk(m)
		}
		if g := m.gates.front(); g != nil && g.free() && m.detail == nil && !m.help && !g.sending {
			g.text.insert(v.Content)
		} else if m.composerFocused() && !m.sending {
			m.gates.disarm()
			timer = picturePathPaste(m, v.Content)
		}
	case tea.WindowSizeMsg:
		old := m.frame.Size
		m.frame.Layout = parts.Measure(v.Width, v.Height)
		if old != parts.Tiny && m.frame.Size == parts.Tiny {
			m.help = false
			m.closeDetail()
			m.gates.stop = ""
			if g := m.gates.front(); g != nil {
				g.shown, g.armed = false, false
			}
		}
		timer = fitSend(m)
	case tea.ColorProfileMsg:
		m.profile = v.Profile
		m.frame.Theme = theme.Resolve(m.profile, m.dark)
	case tea.BackgroundColorMsg:
		m.dark = v.IsDark()
		m.frame.Theme = theme.Resolve(m.profile, m.dark)
	case scrollbackFlushed:
		m.printing = false
	case detailLoaded:
		if m.detail == v.owner {
			m.detail.loaded = &v
		}
	case tea.KeyPressMsg:
		if cmd, done := keyPress(m, v); done {
			return m, cmd
		}
	default:
		handled, cmd := featureMessage(m, msg)
		if !handled {
			return m, nil
		}
		timer = cmd
	}
	if m.detail != nil {
		m.drawDetail()
		return m, timer
	}
	if m.accountModal() || openView(m) != nil || m.list != nil || m.help {
		return m, timer
	}
	return m, tea.Batch(m.commitFinished(), timer)
}

func (m *Model) header() []string {
	title := m.state.Threads[m.options.Thread].Title
	connected := ""
	for _, account := range m.providers() {
		if account.State == p.SignedIn {
			connected = m.words("Connected", "연결됨")
			break
		}
	}
	if !startScreen(m, m.activeTurn() != nil) {
		return m.frame.AppHeader(m.options.Workspace, title, connected, m.options.RedirectedFromHome)
	}
	if title == "" {
		title = connected
	}
	return m.frame.Header(m.options.Workspace, title, m.options.RedirectedFromHome)
}

func (m *Model) View() tea.View {
	v := notifyView(m, tea.NewView(""))
	c := m.state.Computer
	m.frame.ControlActive = c != nil && c.Active && !c.Paused
	m.frame.Planning = planModeOn(m, m.options.Thread)
	m.frame.NotKept = leaveMarked(m, m.options.Thread)
	f := m.frame
	v.AltScreen = f.Full
	if f.Width < 1 || f.Height < 1 {
		return v
	}
	var hint string
	if m.historyBlocked {
		if reason := historyReason(m); reason != "" {
			hint = f.Theme.Info.Render(ansi.Truncate(reason, f.Width, "…"))
		}
	}
	modal := func(content string) string {
		if hint == "" {
			return content
		}
		_, rest, multi := strings.Cut(content, "\n")
		if multi {
			return hint + "\n" + rest
		}
		return hint
	}
	if m.help && f.Size != parts.Tiny {
		v.AltScreen, v.Content = true, modal(helpFrame(m))
		return v
	}
	if m.detail != nil && f.Size != parts.Tiny {
		v.AltScreen = true
		v.Content = modal(detailFrame(m))
		return v
	}
	if f.Size == parts.Tiny {
		if hint != "" && (m.gates.front() == nil || f.Height <= 2) {
			v.Content = hint
			return v
		}
		card := m.card(2)
		if hint != "" {
			v.Content = strings.Join(append(card, hint), "\n")
		} else if len(card) != 0 {
			v.Content = strings.Join(withExitNotice(m, card), "\n")
		} else if row := exitNotice(m); row != "" {
			v.Content = row
		} else {
			v.Content = f.TinyNotice()
		}
		return v
	}
	if m.accountModal() {
		v.Content = modal(m.signInFrame())
		return v
	}
	if m.list != nil {
		return m.list.draw(m)
	}
	if content, cursor, open := viewFrame(m); open {
		v.AltScreen, v.Content, v.Cursor = true, modal(content), cursor
		return v
	}
	var header, body []string
	if !m.headerPrinted {
		header = m.header()
	}
	start := startRows(m, f.Width)
	header = append(header, start...)
	if len(m.away) != 0 {
		header = append(header, awayLine(m))
	}
	turn := m.activeTurn()
	working := turn != nil
	now := m.now()
	f.Readings = m.plan.readings(turn, m.providers(), now)
	bottom, x, cursorFromEnd := m.bottom(turn, f, now)
	if hint != "" {
		bottom = append([]string{hint}, bottom...)
	}
	banner := computerBanner(m)
	card := m.card(f.Height - len(header) - len(bottom) - len(banner))
	room := max(0, f.Height-len(header)-len(card)-len(bottom)-len(banner))
	if startScreen(m, working) {
		var marked bool
		brand := len(m.header()) + len(start)
		body, marked = f.Empty(m.options.Workspace, m.options.RedirectedFromHome, startRows(m, f.Width-2), room+brand, starterNumber(m.input.text), now)
		if marked {
			header, room = header[brand:], room+brand
		}
		if len(body) > room {
			body = slices.DeleteFunc(body, func(s string) bool { return s == "" })
		}
	} else if m.render != nil {
		focused := m.focused()
		anchor := -1
		var ends []visibleItem
		position := 0
		steps := runs(m)
		for at, id := range m.state.Order {
			body = append(body, skillsAskRows(m, f, at)...)
			if g := m.gates.front(); g != nil && g.q != nil && g.item == id {
				continue
			}
			if steps.folded[id] {
				continue
			}
			if !items.Hidden(m.state.Items[id]) {
				position++
			}
			if id == focused && m.focus != "" {
				anchor = len(body)
			}
			var rows []string
			if !m.printed[id] {
				if line := steps.line(m, id); line != "" {
					rows = strings.Split(line, "\n")
					if id == focused && m.focus != "" && !steps.handoutLive(id) {
						markFocus(rows, f)
					}
				}
			}
			if id == focused {
				open := m.canOpen(id)
				if len(rows) == 0 && (m.focus != "" || open) && !steps.handoutLive(id) {
					rows = []string{f.FocusLine(m.state.Items[id].Display, position)}
				}
				if open && !items.Card(m.state.Items[id]) {
					n := 0
					for n < len(rows) && rows[n] == "" {
						n++
					}
					rows = slices.Insert(rows, min(n+1, len(rows)), "  "+f.Theme.Info.Render(f.Copy.OpenResult))
					if m.focus == "" && len(rows) > room {
						anchor = len(body)
					}
				}
			}
			body = append(body, rows...)
			if len(rows) > 0 {
				ends = append(ends, visibleItem{id, len(body) - len(rows)})
			}
		}
		body = append(body, skillsAskRows(m, f, len(m.state.Order))...)
		if anchor >= 0 && len(body)-room > anchor {
			body = body[:anchor+room]
		}
		if f.Full && len(body) > room {
			body = body[:len(body)-min(m.scroll, len(body)-room)]
		}
		if room > 0 {
			for _, item := range slices.Backward(ends) {
				if item.row < len(body) {
					remember(m, item.id)
					break
				}
			}
		}
	}
	if len(m.state.Order) == 0 {
		remember(m, "")
	}
	for _, id := range m.gates.unbound {
		body = append(body, "  "+f.Theme.Dim.Render(ansi.Truncate(m.gates.notes[id], f.Prose-2, "…")))
	}
	if line := turnFailure(m); line != "" {
		body = append(body, line)
	}
	if m.waitingSince != nil {
		body = append(body, firstRow(m, now))
	}
	v.Content = f.Join(header, body, append(banner, card...), bottom, f.Full)
	if g := m.gates.front(); g != nil && g.free() && !m.help {
		v.Cursor = tea.NewCursor(g.cursorX, strings.Count(v.Content, "\n")+1-len(bottom)-len(card)+g.cursorY)
	} else if m.composerFocused() {
		v.Cursor = tea.NewCursor(x, strings.Count(v.Content, "\n")-cursorFromEnd)
	}
	return v
}
