package screen

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/clipboard"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type planChangeSlot struct {
	seen    map[p.ItemID]bool
	card    *parts.PlanChangeState
	copying bool
	write   func(context.Context, string) error
}

type planChangeCopied struct {
	address string
	err     error
}

func init() {
	register(feature{
		name: "plan-change", rank: 30,
		synced:   planChangeSynced,
		message:  planChangeMessage,
		cardOpen: func(m *Model) bool { return slot[planChangeSlot](m).card != nil },
		cardKey:  planChangeKey,
		card:     func(m *Model, _ int) []string { return parts.PlanChangeCard(m.frame, *slot[planChangeSlot](m).card) },
	})
}

func planChangeSynced(m *Model) tea.Cmd {
	s := slot[planChangeSlot](m)
	if s.seen == nil {
		s.seen = map[p.ItemID]bool{}
	}
	for id, item := range m.state.Items {
		if s.seen[id] || item.Kind != p.ItemNotice || item.Detail == nil || item.Detail.PlanPage == nil {
			continue
		}
		s.seen[id] = true
		if _, live := m.state.ActiveTurns[item.Turn]; live {
			page := item.Detail.PlanPage
			s.card, s.copying = &parts.PlanChangeState{Provider: page.Provider, Address: page.Address}, false
		}
	}
	return nil
}

func planChangeKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	s := slot[planChangeSlot](m)
	switch k.String() {
	case "esc":
		s.card = nil
	case "enter":
		if k.IsRepeat || s.copying || s.card.Address == "" {
			return nil
		}
		s.copying = true
		write := s.write
		if write == nil {
			write = clipboard.Write
		}
		address := s.card.Address
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return planChangeCopied{address, write(ctx, address)}
		}
	}
	return nil
}

func planChangeMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(planChangeCopied)
	if !ok {
		return false, nil
	}
	s := slot[planChangeSlot](m)
	if s.card != nil && s.card.Address == r.address {
		s.copying = false
		s.card.Copied, s.card.CopyFailed = r.err == nil, r.err != nil
	}
	return true, nil
}
