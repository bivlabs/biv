package screen

import (
	tea "charm.land/bubbletea/v2"
	"github.com/bivlabs/biv/internal/screen/parts"
)

func keyPress(m *Model, v tea.KeyPressMsg) (cmd tea.Cmd, done bool) {
	if c := m.state.Computer; v.String() == "esc" && c != nil && (c.Active || c.Paused) {
		if v.IsRepeat {
			return nil, true
		}
		if c.Active && !c.Paused {
			m.exit.armed, m.exit.failed = false, false
			_, cmd := m.stopKey("esc")
			return cmd, true
		}
	}
	if m.historyBlocked && m.frame.Size == parts.Tiny && m.frame.Height <= 2 && m.gates.front() != nil &&
		v.String() != "ctrl+r" && v.String() != "ctrl+c" {
		m.historyBlocked = false
		return nil, true
	}
	m.historyBlocked = false
	if v.String() == "ctrl+c" {
		if v.IsRepeat {
			return nil, true
		}
		return interrupt(m), true
	}
	m.exit.armed, m.exit.failed = false, false
	if v.String() == "ctrl+r" {
		m.historyBlocked = historyReason(m) != ""
		if m.historyBlocked || m.list != nil {
			return nil, true
		}
		return m.runCommand("/resume", ""), true
	}
	if m.offline() {
		switch v.String() {
		case "enter", "ctrl+p", "ctrl+n":
			return nil, true
		case "esc":
			if !m.help && m.detail == nil && m.list == nil && openView(m) == nil {
				return nil, true
			}
		}
	}
	if m.link == restored {
		m.link = online
	}
	if m.help {
		helpKey(m, v.String())
		if !m.help {
			return m.commitFinished(), true
		}
		return nil, true
	}
	if m.frame.Size == parts.Tiny {
		if handled, cmd := cardKey(m, v); handled {
			return cmd, true
		}
		if m.gates.front() != nil {
			_, cmd := m.gateKey(v)
			return cmd, true
		}
		return nil, true
	}
	if m.accountModal() {
		return m.accountKey(v), true
	}
	if handled, cmd := viewKey(m, v); handled {
		return cmd, true
	}
	if m.list != nil {
		_, cmd := conversationKey(m, v)
		return cmd, true
	}
	if handled, cmd := cardKey(m, v); handled {
		return cmd, true
	}
	if _, mention := mentionShown(m); v.String() == "esc" && m.detail == nil && !mention {
		if handled, cmd := m.gateKey(v); handled {
			return cmd, true
		}
	}
	if handled, cmd := claimKey(m, v); handled {
		return cmd, true
	}
	if handled, cmd := m.commandKey(v); handled {
		return cmd, true
	}
	if m.detail == nil && v.String() != "esc" {
		if handled, cmd := m.gateKey(v); handled {
			return cmd, true
		}
	}
	if handled, cmd := m.itemKey(v); handled {
		return cmd, true
	}
	if m.composerFocused() {
		if handled, cmd := m.composerKey(v); handled {
			return cmd, true
		}
	}
	if m.frame.Full {
		step := max(1, m.frame.Height-7)
		switch v.String() {
		case "pgup":
			m.scroll += step
		case "pgdown":
			m.scroll = max(0, m.scroll-step)
		}
	}
	return nil, false
}
