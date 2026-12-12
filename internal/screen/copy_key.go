package screen

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/clipboard"
)

type copyKeySlot struct {
	write func(context.Context, string) error
}

type copyKeyDone struct{ notice string }

func init() {
	register(feature{name: "copy-key", rank: 30, claim: copyKeyClaim, message: copyKeyMessage})
}

func copyKeyClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	if k.String() != "ctrl+y" || m.detail != nil || m.gates.front() != nil {
		return false, nil
	}
	item, ok := m.state.Items[m.focused()]
	if !ok || item.Kind != p.ItemMessage || item.Text == "" || item.Role != p.RoleUser && item.Role != p.RoleBiv {
		return false, nil
	}
	labels := m.frame.Copy.Clipboard
	done := labels.CopiedAnswer
	if item.Role == p.RoleUser {
		done = labels.CopiedRequest
	}
	write := slot[copyKeySlot](m).write
	if write == nil {
		write = clipboard.Write
	}
	text := item.Text
	return true, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := write(ctx, text); err != nil {
			return copyKeyDone{labels.CopyFailed}
		}
		return copyKeyDone{done}
	}
}

func copyKeyMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(copyKeyDone)
	if !ok {
		return false, nil
	}
	m.notice = r.notice
	return true, nil
}
