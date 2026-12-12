package modelroster_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestModelSlotsKeepSubscriptionRoutesAndTheirLines(t *testing.T) {
	store, err := modelroster.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if slots, err := store.Slots(); err != nil || len(slots) != 0 {
		t.Fatalf("a new store has slots %+v: %v", slots, err)
	}
	plan := modelroster.Slot{Name: "plan",
		Primary:  modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5"},
		Fallback: &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6-astra", Effort: "high"},
		SwitchAt: 20, StopAt: 3}
	saved, err := store.SetSlots(t.Context(), []modelroster.Slot{plan})
	if err != nil || !reflect.DeepEqual(saved, []modelroster.Slot{plan}) {
		t.Fatalf("saved %+v: %v", saved, err)
	}
	if got, found, err := store.Slot("plan"); err != nil || !found || !reflect.DeepEqual(got, plan) {
		t.Fatalf("read back %+v (%v): %v", got, found, err)
	}
	build := func(change func(*modelroster.Slot)) []modelroster.Slot {
		slot := modelroster.Slot{Name: "build", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
			Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}
		change(&slot)
		return []modelroster.Slot{slot}
	}
	for name, slots := range map[string][]modelroster.Slot{
		"an API-key primary":      build(func(s *modelroster.Slot) { s.Primary.Auth = "api-key" }),
		"an API-key fallback":     build(func(s *modelroster.Slot) { s.Fallback.Auth = "api-key" }),
		"a same-provider backup":  build(func(s *modelroster.Slot) { s.Fallback.Provider = "openai" }),
		"a stop above the switch": build(func(s *modelroster.Slot) { s.SwitchAt, s.StopAt = 3, 20 }),
		"a line above 100":        build(func(s *modelroster.Slot) { s.SwitchAt = 101 }),
		"an uppercase name":       build(func(s *modelroster.Slot) { s.Name = "Build" }),
		"a repeated name":         append(build(func(*modelroster.Slot) {}), build(func(*modelroster.Slot) {})...),
	} {
		if _, err := store.SetSlots(t.Context(), slots); !errors.Is(err, modelroster.ErrInvalidSlots) {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
	if got, err := store.Slots(); err != nil || !reflect.DeepEqual(got, []modelroster.Slot{plan}) {
		t.Fatalf("refusals changed the slots to %+v: %v", got, err)
	}
}
