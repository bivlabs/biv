package extbind

import (
	"context"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/trust"
)

type AdminItem struct {
	trust.Subject
	Fingerprint trust.Fingerprint
	State       trust.Decision
	Requires    string
	Hooks       []hooks.Hook
	Servers     []Server
}

func (b *Binder) AdminItems(ctx context.Context, scope extport.Scope) ([]AdminItem, error) {
	rows, err := b.inventory(ctx, scope, false)
	if err != nil {
		return nil, err
	}
	current, err := b.resolve(ctx, rows)
	if err != nil {
		return nil, err
	}
	states := make(map[*entry]trust.Decision)
	items := make([]AdminItem, 0, len(current))
	for _, r := range current {
		item := AdminItem{Subject: r.subject, Fingerprint: r.digest, State: r.state, Hooks: r.hooks, Servers: r.servers}
		if p := r.parent; p != nil && states[p] != trust.Allowed {
			item.Requires = p.subject.ID
		}
		states[r.entry] = r.state
		items = append(items, item)
	}
	return items, nil
}

func (b *Binder) SetAdminDecision(ctx context.Context, scope extport.Scope, item AdminItem, decision trust.Decision) error {
	rows, err := b.inventory(ctx, scope, false)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.subject != item.Subject || row.digest != item.Fingerprint {
			continue
		}
		_, previous, err := b.trust.Get(ctx, row.subject, row.digest)
		if err != nil {
			return err
		}
		if err = b.trust.Decide(ctx, row.subject, previous, row.digest, decision); err != nil {
			return err
		}
		current, err := b.resolve(ctx, rows)
		if err != nil {
			return err
		}
		for _, r := range current {
			if r.entry == row || r.parent == row {
				if err := b.syncSkills(ctx, scope, r); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return trust.ErrConflict
}

func (b *Binder) FirstRemoteListing(ctx context.Context, scope extport.Scope, item AdminItem) error {
	if item.Kind != trust.KindMCPServer || item.State == trust.Allowed {
		return nil
	}
	current, err := b.enabled(ctx, scope)
	if err != nil {
		return err
	}
	for _, srv := range current {
		if srv.ID == item.ID && srv.Fingerprint == item.Fingerprint && srv.Config.Transport == "http" {
			_, err := b.list(ctx, srv, scope)
			return err
		}
	}
	return nil
}
