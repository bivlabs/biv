package screen

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

func init() {
	register(feature{name: "request-jump", rank: 30, claim: requestJumpClaim})
}

func requestJumpClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	key := k.String()
	if key != "alt+up" && key != "alt+down" || m.input.text != "" || m.detail != nil || m.gates.front() != nil {
		return false, nil
	}
	order := m.visible()
	var requests []int
	for i, id := range order {
		if it := m.state.Items[id]; it.Kind == p.ItemMessage && it.Role == p.RoleUser {
			requests = append(requests, i)
		}
	}
	if len(requests) == 0 {
		return false, nil
	}
	pos := slices.Index(order, m.focused())
	target := -1
	if key == "alt+up" {
		for _, i := range slices.Backward(requests) {
			if i < pos {
				target = i
				break
			}
		}
	} else {
		for _, i := range requests {
			if i > pos {
				target = i
				break
			}
		}
	}
	if target >= 0 {
		m.focus, m.scroll = order[target], 0
	}
	return true, nil
}
