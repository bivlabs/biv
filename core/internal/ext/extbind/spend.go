package extbind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func (b *Binder) reserve(ctx context.Context, s extport.Scope, t extport.Tool, callID string) (int64, error) {
	charge, err := b.spend.Reserve(ctx, t.Server, t.RemoteName, callID, t.Price)
	var refusal *spend.Refusal
	if errors.As(err, &refusal) {
		n := protocol.ExtensionNotice{Event: "spend_refused", Name: t.Server, Tool: t.RemoteName, CallID: callID, Outcome: refusal.Outcome()}
		return 0, errors.Join(fmt.Errorf("%w: %w", tools.ErrPermission, refusal), announce(s, n))
	}
	return charge, err
}

func spendRequest(call provider.ToolCall) (string, *spend.Amount, error) {
	var q struct {
		Service, Amount, Currency string
		Clear                     bool
	}
	if err := json.Unmarshal(call.Arguments, &q); err != nil {
		return "", nil, err
	}
	if q.Clear {
		return q.Service, nil, nil
	}
	a, err := spend.ParseAmount(q.Amount, q.Currency)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", tools.ErrArguments, err)
	}
	return q.Service, &a, nil
}

func (b *Binder) SetSpendLimit(ctx context.Context, offered []extport.Tool, call provider.ToolCall) (string, error) {
	service, limit, err := spendRequest(call)
	if err != nil {
		return "", err
	}
	status, err := b.spend.SetLimit(ctx, service, limit, spendPrices(offered, service))
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(status)
	return string(data), err
}

func spendPrices(offered []extport.Tool, service string) []spend.Amount {
	var prices []spend.Amount
	for _, t := range offered {
		if t.Server == service && t.Price != nil {
			prices = append(prices, *t.Price)
		}
	}
	return prices
}

func (b *Binder) SpendLimitActions(ctx context.Context, offered []extport.Tool, call provider.ToolCall) []tools.Action {
	service, limit, err := spendRequest(call)
	if err != nil || limit != nil && !slices.ContainsFunc(spendPrices(offered, service), func(p spend.Amount) bool { return p.Currency == limit.Currency }) {
		return nil
	}
	from := "unknown"
	if status, err := b.spend.Status(ctx, service); err == nil {
		if status.Limit == nil || limit != nil && limit.Currency == status.Limit.Currency && limit.Micros <= status.Limit.Micros {
			return nil
		}
		from = status.Limit.String()
	}
	targets := []tools.ActionTarget{{Kind: "service", Value: service}, {Kind: "limit_from", Value: from}}
	summary := "Clear the daily spending limit of " + service
	if limit != nil {
		targets = append(targets, tools.ActionTarget{Kind: "limit_to", Value: limit.String()})
		summary = "Raise the daily spending limit of " + service + " to " + limit.String()
	}
	return []tools.Action{{Class: tools.SpendLimitRaise, Summary: summary, Targets: targets}}
}
