package screen

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

func requestJumpScreen(t *testing.T, items ...p.Item) *Model {
	t.Helper()
	return findScreen(t, detailState(items...))
}

func requestJumpPress(m *Model, code rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: code, Mod: tea.ModAlt})
	return cmd
}

func TestRequestJumpMovesBetweenRequestsAndStopsAtTheEnds(t *testing.T) {
	m := requestJumpScreen(t,
		findItem("ask1", p.RoleUser, "one"), findItem("a1", p.RoleBiv, "first"),
		findItem("ask2", p.RoleUser, "two"), findItem("a2", p.RoleBiv, "second"),
		findItem("ask3", p.RoleUser, "three"), findItem("a3", p.RoleBiv, "third"),
	)
	m.scroll = 5
	for _, want := range []p.ItemID{"ask3", "ask2", "ask1", "ask1"} {
		requestJumpPress(m, tea.KeyUp)
		if got := m.focused(); got != want {
			t.Fatalf("Alt+Up focus %q want %q", got, want)
		}
	}
	if m.scroll != 0 {
		t.Fatalf("scroll %d after jumping", m.scroll)
	}
	for _, want := range []p.ItemID{"ask2", "ask3", "ask3"} {
		requestJumpPress(m, tea.KeyDown)
		if got := m.focused(); got != want {
			t.Fatalf("Alt+Down focus %q want %q", got, want)
		}
	}
}

func TestRequestJumpIsNotTakenWithTextOrWithoutRequests(t *testing.T) {
	m := requestJumpScreen(t,
		findItem("ask1", p.RoleUser, "one"), findItem("a1", p.RoleBiv, "first"),
		findItem("ask2", p.RoleUser, "two"), findItem("a2", p.RoleBiv, "second"),
	)
	typeKeys(m, "draft")
	requestJumpPress(m, tea.KeyUp)
	if m.focus != "" || m.focused() != "a2" {
		t.Fatalf("focus moved with text in the box: %q", m.focus)
	}

	m = requestJumpScreen(t, findItem("a1", p.RoleBiv, "first"), findItem("a2", p.RoleBiv, "second"))
	requestJumpPress(m, tea.KeyUp)
	if m.focus != "" {
		t.Fatalf("focus moved with no request: %q", m.focus)
	}
}
