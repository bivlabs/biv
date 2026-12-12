package screen

import (
	"errors"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/charmbracelet/x/ansi"
)

type linkPhase uint8

const (
	online linkPhase = iota
	lost
	reconnecting
	restored
	unavailable
)

type recovery struct {
	link      linkPhase
	replayEnd *uint64
}

func nextEvent(c *conn.Client) tea.Cmd {
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		e, ok := <-c.Events()
		if !ok {
			return nil
		}
		return e
	}
}

func (m *Model) offline() bool {
	return m.link == lost || m.link == reconnecting || m.link == unavailable
}

func connectionEvent(m *Model, e conn.Event) (tea.Model, tea.Cmd) {
	s := m.live
	var err error
	var reread tea.Cmd
	switch {
	case e.Disconnected != nil:
		m.waitingSince = nil
		m.link, m.replayEnd = lost, nil
		if m.retryStart != nil {
			m.blockedKey, m.retryStart = m.submitKey, nil
		}
		m.gates.disarm()
		m.gates.stop = ""
	case e.Reconnecting:
		m.link = reconnecting
	case e.Attach != nil:
		a := e.Attach
		fresh := s.Incarnation == "" || m.offline()
		if a.Mode == p.AttachSnapshot {
			err = s.Reset(*a)
			if m.offline() && m.threads != nil && m.history.Thread.ID != "" {
				reread = conversationCall(m, "refresh", m.history.Thread.ID)
			}
		} else if a.Mode != p.AttachReplay || a.From != s.Seq || a.Incarnation != s.Incarnation {
			err = errors.New("replay does not match the current view")
		}
		if reread == nil && m.offline() && m.threads != nil && leaveMarked(m, m.history.Thread.ID) {
			reread = conversationCall(m, "refresh", m.history.Thread.ID)
		}
		if fresh {
			picturesLocalSeed(m, &s)
		}
		if m.offline() {
			m.replayEnd = new(a.Seq)
		}
	case e.Notification != nil:
		err = s.Apply(*e.Notification)
	}
	if err != nil {
		m.link = unavailable
		return m, nil
	}
	if m.replayEnd != nil && s.Seq >= *m.replayEnd {
		m.link, m.replayEnd = restored, nil
	}
	_, ui := m.Update(s)
	return m, tea.Batch(ui, nextEvent(m.options.Connection), reread)
}

func recoveryFooter(m *Model) string {
	f := m.frame
	tone := f.Theme.Bad
	var status string
	switch m.link {
	case lost:
		status = m.words("✗ Lost the connection to Biv. Reconnecting automatically.", "✗ Biv와 연결이 끊겼어요. 자동으로 다시 연결할게요.")
	case reconnecting:
		tone = f.Theme.Warn
		status = m.words("◌ Reconnecting to Biv…", "◌ Biv에 다시 연결하고 있어요.")
	case unavailable:
		status = m.words("✗ Couldn't restore this conversation. Reopen the screen.", "✗ 대화를 불러오지 못했어요. 화면을 다시 열어 주세요.")
	case restored:
		tone = f.Theme.OK
		status = m.words("✓ Reconnected to Biv.", "✓ Biv에 다시 연결됐어요.")
	default:
		return ""
	}
	if m.link != restored && m.gates.front() == nil && !m.sending && m.input.text == "" {
		hint := "? " + f.Copy.Help
		if room := f.Width - ansi.StringWidth(hint); room > ansi.StringWidth(status) {
			return tone.Inherit(f.Theme.Bar).Width(room).Render(status) + f.Theme.Dim.Inherit(f.Theme.Bar).Render(hint)
		}
	}
	return tone.Inherit(f.Theme.Bar).Width(f.Width).Render(ansi.Truncate(status, f.Width, "…"))
}

func turnFailure(m *Model) string {
	t, ok := m.state.FailedTurns[m.options.Thread]
	if !ok {
		return ""
	}
	for _, i := range m.state.Items {
		if i.Turn == t.ID && i.Kind == p.ItemError && i.State == p.ItemFailed && i.Display == t.Display {
			return ""
		}
	}
	return items.FailureLine(t.Display, false, m.options.Language, m.frame.Prose, m.frame.Theme)
}
