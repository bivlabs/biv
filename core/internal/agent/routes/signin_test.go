package routes

import (
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestASwitchedRouteKeepsItsLastSignInUntilACheckReplacesIt(t *testing.T) {
	roster, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	slot := modelroster.Slot{Name: "claude",
		Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-only"}, SwitchAt: 20, StopAt: 3}
	if _, err := roster.SetSlots(t.Context(), []modelroster.Slot{slot}); err != nil {
		t.Fatal(err)
	}
	checked := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	var owner *Owner
	var switchDuringCheck bool
	owner = New(nil, nil, func() time.Time { return checked }, func(provider.Name, provider.AuthMode) string {
		if switchDuringCheck {
			owner.SetOAuthBackend(provider.Anthropic, nil)
			return ""
		}
		return "claude_code_signed_out"
	})
	owner.CheckSlotSignIns(t.Context(), roster, slot.Name)
	signal := owner.SignInSignal()
	owner.SetOAuthBackend(provider.Anthropic, nil)
	select {
	case <-signal:
	default:
		t.Fatal("switching the route woke nothing that waits for it")
	}
	assertLastAnswer := func() {
		t.Helper()
		_, _, err := owner.Select(slot, nil, checked.Add(time.Second), false)
		var refusal *SlotUnavailableError
		known := owner.knownSignIn(slot.Primary)
		if !errors.As(err, &refusal) || !refusal.CheckedAt.Equal(checked) || !known.stale {
			t.Fatalf("a switched route resolved with %v (answer %+v)", err, known)
		}
	}
	assertLastAnswer()
	switchDuringCheck = true
	owner.CheckSlotSignIns(t.Context(), roster, slot.Name)
	assertLastAnswer()
}
