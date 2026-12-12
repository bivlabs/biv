package screen

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/clipboard"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/picturepath"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

type composer struct {
	input         editor
	images        []attachment
	notice        string
	action        actionKind
	stopTarget    p.TurnID
	stopSession   string
	help          bool
	reading       bool
	sending       bool
	waitingSince  *time.Time
	submitKey     string
	blockedKey    string
	retryStart    *p.TurnStartParams
	peer          turnPeer
	readClipboard func(context.Context) ([]byte, string, error)
	draftPath     string

	picturePathRead func(context.Context, string) (attachments.File, error)
}

func (m *Model) initComposer() {
	m.readClipboard = clipboard.Read
	m.picturePathRead = attachments.Read
	if m.options.Connection != nil {
		m.peer = m.options.Connection
	}
	m.restoreDraft()
}

func (m *Model) words(en, ko string) string {
	if m.options.Language == "ko" {
		return ko
	}
	return en
}

func (m *Model) activeTurn() *p.Turn {
	var active *p.Turn
	for _, t := range m.state.ActiveTurns {
		if t.Thread == m.options.Thread && (active == nil || t.StartedAt.After(active.StartedAt) || t.StartedAt.Equal(active.StartedAt) && t.ID > active.ID) {
			active = &t
		}
	}
	return active
}

type elapsedTick struct{}

func (m *Model) elapsedTick() tea.Cmd {
	t := m.activeTurn()
	if m.tickPending {
		return nil
	}
	delay := time.Second
	if !m.frame.Theme.Motion {
		delay *= 5
	}
	expiry := featureDeadline(m)
	if t == nil || t.StartedAt.IsZero() {
		_, until := m.signInWarning()
		if expiry > 0 && (until <= 0 || expiry < until) {
			until = expiry
		}
		if until <= 0 {
			return nil
		}
		delay = min(until, 5*time.Second)
	}
	if expiry > 0 {
		delay = min(delay, expiry)
	}
	m.tickPending = true
	return func() tea.Msg {
		return tea.Tick(delay, func(time.Time) tea.Msg { return elapsedTick{} })()
	}
}

func stageOf(s view.State, turn p.TurnID) (string, []string) {
	for _, id := range slices.Backward(s.Order) {
		if i := s.Items[id]; i.Turn == turn && i.Kind == p.ItemPlan && i.Detail != nil && i.Detail.Plan != nil {
			return i.Detail.Plan.Stage, i.Detail.Plan.Skipped
		}
	}
	return "", nil
}

func workStarted(s view.State, turn p.TurnID) bool {
	for _, id := range s.Order {
		i := s.Items[id]
		if i.Turn == turn && (i.Kind == p.ItemPlan || i.Kind == p.ItemTool || i.Kind == p.ItemEvidence ||
			i.Kind == p.ItemNotice && i.Detail != nil && i.Detail.Tool != "") {
			return true
		}
	}
	return false
}

type motionTick struct{}

func (m *Model) motionTick() tea.Cmd {
	work := (m.activeTurn() != nil || m.waitingSince != nil) && m.gates.front() == nil
	if m.motionPending || !m.frame.Theme.Motion || !(work || limitsOpen(m) && m.plan.asking) {
		return nil
	}
	m.motionPending = true
	return func() tea.Msg {
		return tea.Tick(parts.Beat, func(time.Time) tea.Msg { return motionTick{} })()
	}
}

func (m *Model) composerFocused() bool {
	g := m.gates.front()
	return m.detail == nil && !m.help && (g == nil || g.q == nil) && m.frame.Size != parts.Tiny && openCard(m) == nil
}

func (m *Model) insert(s string) {
	defer undoWatch(m, undoSingle)()
	m.input.insert(s)
	m.changed()
}

func (m *Model) changed() {
	m.commands.selected = 0
	m.action = ""
	m.submitKey, m.notice, m.blockedKey, m.retryStart = "", "", "", nil
	m.saveDraft()
}

func clearDraft(m *Model) {
	defer undoWatch(m, undoSingle)()
	previous := m.composer
	m.input = editor{}
	m.changed()
	if m.notice != "" {
		previous.notice = m.notice
		m.composer = previous
		return
	}
	m.action = draftCleared
	if len(m.images) != 0 {
		m.images = nil
		m.notice = m.words("Cleared the draft and its attachments.", "초안과 첨부 파일을 지웠어요.")
	} else {
		m.notice = m.words("Cleared the draft.", "초안을 지웠어요.")
	}
}

func (m *Model) composerKey(k tea.KeyPressMsg) (handled bool, cmd tea.Cmd) {
	defer undoWatch(m, undoKind(k))()
	defer func() {
		if handled {
			cmd = tea.Batch(cmd, mentionAsk(m))
		}
	}()
	if m.sending {
		return true, nil
	}
	switch k.String() {
	case "?":
		if m.input.text == "" {
			m.help = true
			return true, nil
		}
	case "enter":
		text := m.input.text
		if prompt := starterPrompt(m); prompt != "" {
			text = prompt
		}
		cmd := m.submit(text)
		if cmd != nil && m.waitingSince != nil {
			return true, tea.Batch(cmd, m.motionTick())
		}
		return true, cmd
	case "tab":
		if nextTab(m) {
			return true, nil
		}
		if prompt := starterPrompt(m); prompt != "" {
			m.input = editor{}
			m.insert(prompt)
			return true, nil
		}
	case "shift+enter", "alt+enter", "ctrl+j":
		m.input.insertFrom("\n", true)
		m.changed()
		return true, nil
	case "ctrl+v":
		if m.reading {
			return true, nil
		}
		m.reading = true
		read := m.readClipboard
		return true, func() tea.Msg {
			data, text, err := read(context.Background())
			return clipboardResult{data, text, err}
		}
	case "esc":
		if m.activeTurn() == nil {
			clearDraft(m)
		}
		return true, nil
	case "up", "down":
		if m.input.move(k.String(), draftWidth(m.frame)) {
			return true, nil
		}
	}
	old := m.input.text
	if m.input.edit(k.String()) {
		if old != m.input.text {
			m.changed()
		}
		return true, nil
	}
	if k.Text != "" {
		m.input.insertFrom(k.Text, true)
		m.changed()
		return true, nil
	}
	return false, nil
}

type clipboardResult struct {
	data []byte
	text string
	err  error
}

func (m *Model) acceptClipboard(v clipboardResult) {
	defer undoWatch(m, undoSingle)()
	m.reading = false
	switch {
	case v.err != nil:
		m.notice = m.words("Couldn't read the clipboard.", "클립보드를 읽지 못했어요.")
	case len(v.data) > 0 && picturesLocalOn(m):
		picturesLocalPaste(m, v.text)
	case len(v.data) > 0:
		if !uploadAvailable(m.peer) {
			m.notice = m.words("Image attachments aren't available here.", "여기서는 이미지를 첨부할 수 없어요.")
			return
		}
		m.images = append(m.images, attachment{key: rand.Text(), data: v.data})
		m.changed()
	case v.text != "":
		m.insert(v.text)
	}
}

const picturePathMost = 8

const picturePathWait = 15 * time.Second

type picturePathState struct{ reading bool }

var picturePathKind = errors.New("a kind of picture Biv does not attach")

type picturePathResult struct {
	paste string
	files []attachment
	err   error
}

func init() {
	register(feature{name: "picture-path", message: picturePathMessage})
}

func picturePathPaste(m *Model, paste string) tea.Cmd {
	paths := picturepath.Paths(paste)
	if paths != nil && picturesLocalOn(m) {
		return picturesLocalPath(m, paste)
	}
	if paths == nil || m.reading {
		m.insert(paste)
		return nil
	}
	m.reading = true
	slot[picturePathState](m).reading = true
	read := m.picturePathRead
	return func() tea.Msg {
		files, err := picturePathReadAll(read, paths)
		return picturePathResult{paste: paste, files: files, err: err}
	}
}

func picturePathReadAll(read func(context.Context, string) (attachments.File, error), paths []string) ([]attachment, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(len(paths))*picturePathWait)
	defer cancel()
	steps := make(chan picturePathResult, len(paths))
	go func() {
		for _, path := range paths {
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				steps <- picturePathResult{}
				return
			}
		}
		for _, path := range paths {
			if !picturepath.Taken(path) {
				steps <- picturePathResult{err: picturePathKind}
				return
			}
			f, err := read(ctx, path)
			steps <- picturePathResult{files: []attachment{{key: rand.Text(), data: f.Data, picturePathType: f.Ref.MediaType}}, err: err}
			if err != nil {
				return
			}
		}
	}()
	var files []attachment
	for range paths {
		limit := time.NewTimer(picturePathWait)
		select {
		case step := <-steps:
			limit.Stop()
			if step.err != nil || step.files == nil {
				return nil, step.err
			}
			files = append(files, step.files...)
		case <-limit.C:
			return nil, context.DeadlineExceeded
		}
	}
	return files, nil
}

func picturePathReading(m *Model) string {
	if !slot[picturePathState](m).reading {
		return ""
	}
	return m.words("Reading the image…", "이미지를 읽고 있어요…")
}

func picturePathMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	v, ok := msg.(picturePathResult)
	if !ok {
		return false, nil
	}
	defer undoWatch(m, undoSingle)()
	m.reading, slot[picturePathState](m).reading = false, false
	notice := ""
	switch {
	case v.err != nil:
		notice = picturePathNotice(m, v.err)
	case v.files == nil:
	case !uploadAvailable(m.peer):
		notice = m.words("Image attachments aren't available here, so the path stays as text.", "여기서는 이미지를 첨부할 수 없어서 경로를 글자로 남겼어요.")
	case len(m.images)+len(v.files) > picturePathMost:
		notice = m.words("A request holds up to 8 images, so the path stays as text.", "이미지는 한 번에 8장까지라 경로를 글자로 남겼어요.")
	default:
		m.images = append(m.images, v.files...)
		m.changed()
		return true, nil
	}
	m.insert(v.paste)
	m.notice = notice
	return true, nil
}

func picturePathNotice(m *Model, err error) string {
	switch {
	case errors.Is(err, attachments.ErrTooLarge):
		return m.words("That image is too large to attach, so its path stays as text.", "이미지가 너무 커서 첨부하지 못하고 경로를 글자로 남겼어요.")
	case errors.Is(err, attachments.ErrAnimated):
		return m.words("Moving images can't be attached, so the path stays as text.", "움직이는 이미지는 첨부할 수 없어서 경로를 글자로 남겼어요.")
	case errors.Is(err, picturePathKind):
		return m.words("Biv can't attach this kind of image, so the path stays as text.", "Biv가 첨부할 수 없는 이미지 형식이라 경로를 글자로 남겼어요.")
	}
	return m.words("Couldn't read that image, so its path stays as text.", "이미지를 읽지 못해서 경로를 글자로 남겼어요.")
}

func (m *Model) bottom(turn *p.Turn, f parts.Frame, now time.Time) (rows []string, x, fromEnd int) {
	if m.action == detached || m.exit.receipt != nil {
		return []string{exitNotice(m)}, 0, 0
	}
	f.AccountWarning, _ = m.signInWarning()
	f.Spin = m.spin
	f.Started = len(m.state.Order) > 0
	if turn != nil && workStarted(m.state, turn.ID) {
		elapsed := ""
		if sec := int(m.now().Sub(turn.StartedAt).Seconds()); !turn.StartedAt.IsZero() && sec >= 3 {
			elapsed = f.Copy.Footer.Elapsed(sec)
		}
		if f.Size != parts.Tiny {
			rows = append(rows, "")
		}
		stage, skipped := stageOf(m.state, turn.ID)
		rows = append(rows, f.StageStrip(stage, skipped, elapsed))
	}
	if row := exitNotice(m); row != "" {
		rows = append(rows, row)
	} else if g := m.gates.front(); g != nil && g.needsAnswer {
		rows = append(rows, f.Theme.Dim.Render("  · "+parts.QuestionWords(m.options.Language).Required))
	} else if note := routeRefusedRows(m, f); note != nil {
		rows = append(rows, note...)
	} else if note := cmp.Or(m.notice, picturePathReading(m)); note != "" {
		rows = append(rows, f.Theme.Dim.Render(ansi.Truncate("  · "+note, f.Width, "…")))
	}
	rows = append(rows, mentionAbove(m, f, nextRows(m, f))...)
	box, col, fromEnd := inputDock(m, f, turn != nil)
	rows = append(rows, box...)
	if hint := mentionHint(m, f, nextHint(m, f, turn != nil)); hint != "" {
		rows, fromEnd = append(rows, hint), fromEnd+1
	}
	footer := f.Footer(m.options.Workspace, m.options.RedirectedFromHome, turn, now)
	if g := m.gates.front(); g != nil {
		status, hint := m.words("? Waiting for your answer", "? 답변 기다리는 중"), f.GateKeys(false)
		if g.q != nil {
			words := parts.QuestionWords(m.options.Language)
			hint = words.Select
			if esc := f.EscHint(words.Esc(g.q.Required, g.q.Interview)); esc != "" {
				hint += " · " + esc
			}
		}
		if g.a != nil {
			status, hint = m.words("! Waiting for approval", "! 승인 기다리는 중"), f.GateKeys(true)
			switch {
			case m.input.text != "":
				hint = m.words("Enter Send directions", "Enter 지시 보내기")
			case g.armed:
				hint = m.words("Enter Confirm allow", "Enter 허용 확정") + " · " + f.EscHint(m.words("Esc Back", "Esc 돌아가기"))
			case g.selected != 0:
				hint = m.words("Enter Cancel", "Enter 취소")
			}
		}
		footer = f.GateFooter(status, hint, now)
	} else if f.ControlActive {
		footer = f.GateFooter(m.words("● Using your screen", "● 화면 조작 중"), f.EscHint(""), now)
	}
	if row, open := featureFooter(m, f, now); open {
		footer = row
	}
	if status := recoveryFooter(m); status != "" {
		footer = ansi.Truncate(status, f.Width, "…")
	} else if _, failed := m.state.FailedTurns[m.options.Thread]; failed && turn == nil && m.gates.front() == nil {
		footer = f.GateFooter(m.words("✗ Work stopped", "✗ 작업이 멈췄어요"), "? "+f.Copy.Help, now)
	}
	rows = append(rows, footer)
	if slashInput(m) {
		room := f.Height - len(rows)
		if !m.headerPrinted {
			room -= len(m.header())
		}
		if m.gates.front() != nil {
			room -= 4
		}
		rows = append(completions(m, min(4, room)), rows...)
	}
	return rows, col, fromEnd
}

func draftWidth(f parts.Frame) int { return f.Width - 4 - 4 - 2 }

func inputDock(m *Model, f parts.Frame, working bool) ([]string, int, int) {
	t := f.Theme
	width := f.Width - 4
	inner := width - 4
	var body []string
	if m.gates.stop != "" {
		body = append(body, t.Warn.Inherit(t.Band).Render(m.words("Stop this work? Enter to stop", "진행 중인 작업을 멈출까요? Enter 멈추기")+" · "+f.EscHint(m.words("Esc to keep going", "Esc 계속하기"))))
	}
	if len(m.images) > 0 {
		var chips []string
		for i, a := range m.images {
			size := " · " + imageSize(len(a.data))
			if a.ref != "" {
				size = ""
			}
			chips = append(chips, fmt.Sprintf("[image-%d.png%s]", i+1, size))
		}
		body = append(body, t.Info.Inherit(t.Band).Render(strings.Join(chips, " ")))
	}
	border, prompt, hint := t.Accent, f.Copy.Prompt, t.Pill(f.Copy.SendHint, false)
	if working {
		border, prompt, hint = t.Border, f.Copy.Footer.Steer, t.Dim.Inherit(t.Band).Render(f.EscHint("Esc "+f.Copy.Footer.Stop))
	} else if starterPrompt(m) != "" {
		hint = t.Pill(f.Copy.StartHint, true)
	}
	if openCard(m) != nil {
		prompt, hint = "", ""
	}
	if g := m.gates.front(); g != nil {
		prompt, hint = "", ""
		if g.a != nil {
			prompt = m.words("Type new directions, or choose on the card.", "다른 지시를 적거나 카드에서 선택해 주세요.")
		}
	}
	lines, col, row := m.input.layout(draftWidth(f))
	for i, line := range lines {
		prefix := t.Band.Render("  ")
		if i == 0 {
			prefix = t.Accent.Bold(true).Inherit(t.Band).Render("› ")
		}
		line = t.Ink.Inherit(t.Band).Render(line)
		if m.input.text == "" {
			line = t.Faint.Inherit(t.Band).Render(prompt)
		}
		line = prefix + line
		if gap := inner - ansi.StringWidth(line+hint); i == 0 && len(lines) == 1 && gap > 0 && hint != "" {
			line += t.Band.Render(strings.Repeat(" ", gap)) + hint
		}
		body = append(body, line)
	}
	return parts.Box(width, "", border, t.Band, body), 6 + col, len(lines) + 1 - row
}

func imageSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/1024)
}
