package service_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestModelSelectionPreservesFallbackAndReplaysWithoutRestoringOldChoice(t *testing.T) {
	ctx := t.Context()
	_, who := legacyPrincipal(t)
	r := statefixture.Stores(t, t.TempDir()).Roster
	doc := modelroster.Empty()
	doc.Providers["openai"] = []string{"first", "second"}
	doc.Providers["anthropic"] = []string{"other"}
	if _, err := r.Put(ctx, doc); err != nil {
		t.Fatal(err)
	}
	primary := modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "first"}
	alt := modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "other"}
	if _, err := r.SetSlots(ctx, []modelroster.Slot{{Name: "build", Primary: primary, Fallback: &alt, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	m := service.Models{Roster: r}
	a := p.ModelSelectParams{RequestKey: "choose", Slot: p.ModelSlot{Name: "build", Provider: "openai", Model: "second"}}
	first, err := m.Select(ctx, who, a)
	if err != nil || len(first.Models) != 3 || len(first.Slots) != 1 || first.Slots[0] != a.Slot {
		t.Fatalf("%+v %v", first, err)
	}
	b := a
	b.Slot.Provider, b.Slot.Model = "anthropic", "other"
	if _, err := m.Select(ctx, who, b); !errors.Is(err, core.ErrConflict) {
		t.Fatal(err)
	}
	b.RequestKey = "another"
	if _, err := m.Select(ctx, who, b); err != nil {
		t.Fatal(err)
	}
	retry, err := m.Select(ctx, who, a)
	if err != nil || !reflect.DeepEqual(retry, first) {
		t.Fatalf("retry: %+v %v", retry, err)
	}
	list, err := m.List(ctx, who, p.Empty{})
	if err != nil || len(list.Slots) != 1 || list.Slots[0] != b.Slot {
		t.Fatalf("%+v %v", list, err)
	}
	slot, found, err := r.Slot("build")
	if err != nil || !found || slot.Fallback == nil || slot.Primary != alt || slot.Fallback.Model != "second" || slot.SwitchAt != 20 || slot.StopAt != 3 {
		t.Fatalf("actual slot %+v %v", slot, err)
	}
}
