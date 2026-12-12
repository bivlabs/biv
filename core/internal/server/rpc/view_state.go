package rpc

import (
	"context"
	"slices"

	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func PublishState[T p.AuthState | p.QuotaResult | p.Computer | p.SettingsUpdated](v *View, reading T) error {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	change := p.Change{Seq: v.head + 1}
	x := &v.index
	switch value := any(reading).(type) {
	case p.AuthState:
		if value.ExpiresAt != nil {
			value.ExpiresAt = new(*value.ExpiresAt)
		}
		if err := v.publishLocked("auth/updated", p.AuthChanged{Change: change, Auth: value}, nil); err != nil {
			return err
		}
		if i := slices.IndexFunc(x.auth, func(a p.AuthState) bool { return a.Provider == value.Provider }); i >= 0 {
			x.auth[i] = value
		} else {
			x.auth = append(x.auth, value)
		}
	case p.QuotaResult:
		if err := v.publishLocked("quota/updated", p.QuotaChanged{Change: change, Windows: value.Windows}, nil); err != nil {
			return err
		}
		x.quota = slices.Clone(value.Windows)
		for i, w := range x.quota {
			if w.ResetsAt != nil {
				x.quota[i].ResetsAt = new(*w.ResetsAt)
			}
		}
	case p.Computer:
		if err := v.publishLocked("computer/updated", p.ComputerChanged{Change: change, Computer: value}, nil); err != nil {
			return err
		}
		x.computer = &value
	case p.SettingsUpdated:
		value.Change = change
		if err := v.publishLocked("settings/updated", value, nil); err != nil {
			return err
		}
	}
	return nil
}

func picturesLocalPublish(v *View, language *service.Language, local bool) error {
	current := ""
	if language != nil {
		var err error
		if current, err = language.Current(context.Background()); err != nil {
			return err
		}
	}
	return PublishState(v, p.SettingsUpdated{Language: current, PicturesLocal: &local})
}
