package screen

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRepaintClearsTheScreenAndChangesNothingElse(t *testing.T) {
	m := findScreen(t, detailState(
		findItem("ask", p.RoleUser, "one"), findItem("answer", p.RoleBiv, "first"), findItem("ask2", p.RoleUser, "two"),
	))
	typeKeys(m, "draft")
	m.focus, m.scroll = "answer", 3
	order := len(m.state.Order)

	cmd := press(m, 'l', true)
	if cmd == nil || cmd() != tea.ClearScreen() {
		t.Fatal("Ctrl+L did not return the clear-screen command")
	}
	if m.notice == "" {
		t.Fatal("no notice")
	}
	if m.input.text != "draft" || m.focus != "answer" || m.scroll != 3 || len(m.state.Order) != order {
		t.Fatalf("state changed: draft %q focus %q scroll %d items %d", m.input.text, m.focus, m.scroll, len(m.state.Order))
	}
}
