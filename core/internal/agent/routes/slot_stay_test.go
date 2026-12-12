package routes

import (
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestStayKeepsThePrimaryAtThePlanLinesAndNamesTheOther(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	primary := modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-fixture"}
	fallback := modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-fixture"}
	slot := modelroster.Slot{Name: "work", Primary: primary, Fallback: &fallback, SwitchAt: 20, StopAt: 5}
	roster, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	storagecheck.OK(t, err)
	_, err = roster.SetSlots(t.Context(), []modelroster.Slot{slot})
	storagecheck.OK(t, err)
	plan := func(name string, used float64) quota.Status {
		return quota.Status{Provider: name, Auth: "oauth", Source: "query", ObservedAt: now, Windows: []quota.Window{{Name: "weekly", UsedPercent: used}}}
	}
	for _, tc := range []struct {
		name                      string
		stay, primaryOut          bool
		primaryUsed, fallbackUsed float64
		candidate                 string
		other                     bool
	}{
		{"low stays on the primary", true, false, 90, 10, "primary", false},
		{"low moves when allowed", false, false, 90, 10, "fallback", false},
		{"a stop names the other that could run", true, false, 97, 10, "", true},
		{"a stop with the other low too", true, false, 97, 96, "", false},
		{"a signed-out primary still runs the fallback", true, true, 10, 10, "fallback", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner := New(nil, nil, func() time.Time { return now }, func(name provider.Name, _ provider.AuthMode) string {
				if tc.primaryOut && name == provider.OpenAI {
					return "signed_out"
				}
				return ""
			})
			owner.CheckSlotSignIns(t.Context(), roster, slot.Name)
			chosen, choice, err := owner.Select(slot, []quota.Status{plan("openai", tc.primaryUsed), plan("anthropic", tc.fallbackUsed)}, now, tc.stay)
			if tc.candidate == "" {
				var stop *PlanLimitStopError
				if !errors.As(err, &stop) || stop.Other != tc.other || len(stop.Routes) != 1 || stop.Routes[0].Provider != "openai" {
					t.Fatalf("stop %+v: %v", stop, err)
				}
				return
			}
			want := primary
			if tc.candidate == "fallback" {
				want = fallback
			}
			if err != nil || choice.Candidate != tc.candidate || chosen != want {
				t.Fatalf("chose %+v as %+v: %v", chosen, choice, err)
			}
		})
	}
}
