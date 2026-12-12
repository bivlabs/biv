package screen

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

const planChangeAddress = "https://fixture.invalid/plans"

type planChangeFake struct {
	addresses []string
	err       error
}

func (f *planChangeFake) write(_ context.Context, text string) error {
	f.addresses = append(f.addresses, text)
	return f.err
}

func planChangeState(live bool) view.State {
	s := detailState(p.Item{ID: "plan", Turn: "t1", Kind: p.ItemNotice, State: p.ItemCompleted,
		Display: p.Display{Title: "Plan change", Done: "older words " + planChangeAddress},
		Detail:  &p.ItemDetail{PlanPage: &p.PlanPageNotice{Provider: "openai", Address: planChangeAddress}}})
	if live {
		s.ActiveTurns = map[p.TurnID]p.Turn{"t1": {ID: "t1"}}
	}
	return s
}

func planChangeFrame(m *Model) string { return ansi.Strip(m.View().Content) }

func TestPlanChangeCardCopiesTheAddressAndOpensNothing(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	synctest.Test(t, func(t *testing.T) {
		c, calls := detailPeer(t, nil)
		m := New(Options{Language: "en", Connection: c, DraftDir: t.TempDir()}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		fake := &planChangeFake{}
		slot[planChangeSlot](m).write = fake.write
		m.Update(planChangeState(true))
		card := slot[planChangeSlot](m).card
		if card == nil || !strings.Contains(planChangeFrame(m), planChangeAddress) {
			t.Fatalf("no card for a live plan page:\n%s", planChangeFrame(m))
		}
		cmd := press(m, tea.KeyEnter, false)
		if cmd == nil {
			t.Fatal("Enter did not copy")
		}
		m.Update(cmd())
		if !slices.Equal(fake.addresses, []string{planChangeAddress}) || !card.Copied || card.CopyFailed {
			t.Fatalf("copied %q, card %+v", fake.addresses, *card)
		}
		press(m, tea.KeyEscape, false)
		if slot[planChangeSlot](m).card != nil || strings.Contains(planChangeFrame(m), planChangeAddress) {
			t.Fatalf("Esc left the plan page on screen:\n%s", planChangeFrame(m))
		}
		if len(calls) != 0 {
			t.Fatalf("the hand-off asked the engine for %q", (<-calls).Method)
		}
	})
}

func TestPlanChangeCardStaysClosedForAFinishedTurn(t *testing.T) {
	m := findScreen(t, planChangeState(false))
	m.Update(planChangeState(true))
	if slot[planChangeSlot](m).card != nil || strings.Contains(planChangeFrame(m), planChangeAddress) {
		t.Fatalf("a plan page already shown reopened:\n%s", planChangeFrame(m))
	}
}

func TestPlanChangeCopyFailureSaysSo(t *testing.T) {
	fake := &planChangeFake{err: errors.New("no clipboard")}
	m := findScreen(t, view.State{})
	slot[planChangeSlot](m).write = fake.write
	m.Update(planChangeState(true))
	cmd := press(m, tea.KeyEnter, false)
	if cmd == nil {
		t.Fatal("Enter did not copy")
	}
	m.Update(cmd())
	if card := slot[planChangeSlot](m).card; len(fake.addresses) != 1 || card == nil || card.Copied || !card.CopyFailed {
		t.Fatalf("copied %q, card %+v", fake.addresses, card)
	}
}

func TestAccountLabelsOnTheLimitsCardAndSignInRows(t *testing.T) {
	m, s := accountModel(t, "en", 120, 36)
	s.Auth[0].State, s.Auth[0].Account = p.SignedIn, "do•••@example.com"
	s.Auth[1].State, s.Auth[1].Account = p.Expired, "cl•••@example.org"
	m.accounts = signIn{}
	m.Update(s)
	m.OpenLimits()
	if frame := planChangeFrame(m); !strings.Contains(frame, "do•••@example.com") {
		t.Fatalf("limits card without the account:\n%s", frame)
	}
	press(m, tea.KeyEscape, false)
	for _, logout := range []bool{false, true} {
		openAccountPicker(m, logout)
		frame := planChangeFrame(m)
		if !strings.Contains(frame, "do•••@example.com") || !strings.Contains(frame, "cl•••@example.org") {
			t.Fatalf("logout=%t: rows without the accounts:\n%s", logout, frame)
		}
		press(m, tea.KeyEscape, false)
	}
}
