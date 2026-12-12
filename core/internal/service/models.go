package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type Models struct {
	Roster *modelroster.SQLStore
	Quota  *SubscriptionLimits
}

func (m Models) List(ctx context.Context, who control.Principal, _ p.Empty) (p.ModelListResult, error) {
	if err := require(who, "read"); err != nil {
		return p.ModelListResult{}, err
	}
	v, err := m.Roster.Selection(ctx)
	return rosterResult(v), err
}

func (m Models) Usage(ctx context.Context, who control.Principal, q p.UsageReadParams) (p.UsageReadResult, error) {
	if err := require(who, "read"); err != nil {
		return p.UsageReadResult{}, err
	}
	return core.UsageSpans(ctx, m.Quota.Engine, core.UsageSpanQuery{Workspace: q.Workspace, Days: q.Days, Now: m.Quota.Now()})
}

func rosterResult(v modelroster.Selection) p.ModelListResult {
	out := p.ModelListResult{Models: []p.Model{}, Slots: []p.ModelSlot{}}
	for _, name := range modelroster.Providers {
		for _, id := range v.Document.Providers[name] {
			out.Models = append(out.Models, p.Model{Provider: name, ID: id, Label: id})
		}
	}
	slots, pin := v.Slots, v.Default
	if pin != nil {
		out.Slots = append(out.Slots, p.ModelSlot{Name: "default", Provider: pin.Provider, Model: pin.Model, Effort: pin.Effort})
	}
	for _, s := range slots {
		if pin != nil && s.Name == "default" {
			continue
		}
		out.Slots = append(out.Slots, p.ModelSlot{Name: s.Name, Provider: s.Primary.Provider, Model: s.Primary.Model, Effort: s.Primary.Effort})
	}
	return out
}

func (m Models) Select(ctx context.Context, who control.Principal, q p.ModelSelectParams) (p.ModelListResult, error) {
	var out p.ModelListResult
	if err := require(who, "control"); err != nil {
		return out, err
	}
	if q.RequestKey == "" || len(q.RequestKey) > 128 || !modelroster.ValidSlotName(q.Slot.Name) {
		return out, core.ErrInvalid
	}
	choice := modelroster.Choice{Provider: q.Slot.Provider, Auth: string(provider.OAuth), Model: q.Slot.Model, Effort: q.Slot.Effort}
	raw, err := json.Marshal(q.Slot)
	if err != nil {
		return out, err
	}
	v, err := m.Roster.SelectSlot(ctx, who.Descriptor().ID, q.RequestKey, hash(raw), q.Slot.Name, choice)
	if errors.Is(err, modelroster.ErrSelectionConflict) {
		return out, core.ErrConflict
	}
	if errors.Is(err, modelroster.ErrInvalidDefault) || errors.Is(err, modelroster.ErrInvalidSlots) {
		return out, fmt.Errorf("%w: %v", core.ErrInvalid, err)
	}
	if err != nil {
		return out, err
	}
	return rosterResult(v), nil
}
