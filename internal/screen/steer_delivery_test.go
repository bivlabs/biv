package screen

import (
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

func steerDeliveryFault(d p.SteerDelivery) error {
	return &p.Error{Code: p.CodeBiv, Message: "fixture", Data: &p.ErrorData{Kind: p.ErrConflict, Message: "fixture", Delivery: d}}
}

func steerDeliverySend(t *testing.T, fault error) (*Model, *composerPeer) {
	t.Helper()
	m, c := composeScreen(t)
	c.steerFault = fault
	m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"run": {ID: "run", Thread: m.options.Thread}}})
	m.Update(tea.PasteMsg{Content: "steer text"})
	m.Update(press(m, tea.KeyEnter, false)())
	return m, c
}

func TestSteerDeliveryKeepsOrClearsTheBox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault error
		kept  bool
		line  func(*Model) string
	}{
		{"success from any Biv Core", nil, false, func(m *Model) string { return steerLine(m, p.SteerDelivered) }},
		{"not taken", steerDeliveryFault(p.SteerNotTaken), true, func(m *Model) string { return steerLine(m, p.SteerNotTaken) }},
		{"not now", steerDeliveryFault(p.SteerNotNow), true, func(m *Model) string { return steerLine(m, p.SteerNotNow) }},
		{"older core refuses", steerDeliveryFault(""), true, func(*Model) string { return gateText("fixture") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, c := steerDeliverySend(t, tc.fault)
				want := ""
				if tc.kept {
					want = "steer text"
				}
				if m.input.text != want || m.notice != tc.line(m) || len(c.steer) != 1 || len(c.start) != 0 || m.sending {
					t.Fatalf("box %q, notice %q, steers %d, starts %d", m.input.text, m.notice, len(c.steer), len(c.start))
				}
			})
		})
	}
	m := New(Options{}, nil)
	lines := []string{steerLine(m, p.SteerDelivered), steerLine(m, p.SteerNotTaken), steerLine(m, p.SteerNotNow), gateText("fixture")}
	for i, a := range lines {
		for _, b := range lines[i+1:] {
			if a == "" || a == b {
				t.Fatalf("lines are not distinct: %q", lines)
			}
		}
	}
}

func TestSteerNotTakenWaitsForThePerson(t *testing.T) {
	for _, edit := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			m, c := steerDeliverySend(t, steerDeliveryFault(p.SteerNotTaken))
			line := steerLine(m, p.SteerNotTaken)
			if m.notice != line {
				t.Fatalf("refusal line %q", m.notice)
			}
			m.Update(view.State{})
			if len(c.start) != 0 || m.input.text != "steer text" {
				t.Fatalf("something started by itself: starts %d, box %q", len(c.start), m.input.text)
			}
			text := "steer text"
			if edit {
				m.Update(tea.KeyPressMsg{Text: "!", Code: '!'})
				text += "!"
				if m.notice == line {
					t.Fatal("the line stayed after an edit")
				}
			}
			m.Update(press(m, tea.KeyEnter, false)())
			if len(c.start) != 1 || c.start[0].Text != text || len(c.steer) != 1 || m.notice == line {
				t.Fatalf("send after refusal: starts %+v, steers %d, notice %q", c.start, len(c.steer), m.notice)
			}
		})
	}
}
