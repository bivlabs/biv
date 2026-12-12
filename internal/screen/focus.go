package screen

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func idPosition(order []p.ItemID, id p.ItemID) int { return slices.Index(order, id) + 1 }

func (m *Model) focused() p.ItemID {
	if m.detail != nil {
		return m.detail.item.ID
	}
	order := m.visible()
	if m.focus != "" || len(order) == 0 {
		return m.focus
	}
	return order[len(order)-1]
}

func (m *Model) visible() []p.ItemID {
	steps := runs(m)
	return handoutOrder(steps, slices.DeleteFunc(slices.Clone(m.state.Order), func(id p.ItemID) bool { return items.Hidden(m.state.Items[id]) || steps.folded[id] }))
}

func markFocus(rows []string, f parts.Frame) {
	for j, row := range rows {
		if row != "" {
			rows[j] = f.Theme.Accent.Render("› ") + ansi.Truncate(strings.TrimPrefix(row, "  "), f.Width-2, "")
			return
		}
	}
}

func (m *Model) itemKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	k := key.String()
	if m.detail != nil {
		switch k {
		case "esc", "ctrl+o":
			id := m.detail.item.ID
			m.closeDetail()
			if m.focused() != id {
				m.focus = id
			}
			return true, m.commitFinished()
		case "ctrl+p":
			return true, m.preview()
		default:
			m.scrollDetail(k)
			return true, nil
		}
	}
	switch k {
	case "up", "down":
		order := m.visible()
		if m.input.text != "" || len(order) == 0 {
			return false, nil
		}
		pos := slices.Index(order, m.focused())
		if k == "up" {
			pos--
		} else {
			pos++
		}
		m.focus = order[max(0, min(pos, len(order)-1))]
		m.scroll = 0
	case "ctrl+o":
		if item, ok := m.state.Items[m.focused()]; ok && m.frame.Size != parts.Tiny {
			return true, m.openDetail(item)
		}
	case "ctrl+p":
		return true, m.preview()
	default:
		return false, nil
	}
	return true, nil
}

func (m *Model) canOpen(id p.ItemID) bool {
	c := m.options.Connection
	return !checkMember(m.state.Items[id]) && m.state.Items[id].Open != nil && c != nil && c.PreviewAvailable()
}

func (m *Model) preview() tea.Cmd {
	id := m.focused()
	if !m.canOpen(id) || m.request != nil {
		return nil
	}
	c := m.options.Connection
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := c.OpenPreview(ctx, id); err != nil {
			return conversationReply{preview: id, err: err}
		}
		return nil
	}
}

func previewReply(m *Model, id p.ItemID, err error) {
	if err == nil {
		return
	}
	var fault *p.Error
	message := m.frame.Copy.OpenFailed
	if errors.As(err, &fault) && fault.Data != nil && fault.Data.Kind == p.ErrRefused && fault.Data.Message != "" {
		message = gateText(fault.Data.Message)
	}
	m.closeDetail()
	conversationStatus(m, message)
	if item, ok := m.state.Items[id]; ok && m.frame.Size != parts.Tiny && ansi.StringWidth(message)+4 > m.frame.Width {
		m.detail = &detailView{item: item, previewFailure: message}
		m.drawDetail()
	}
}
