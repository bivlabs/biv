package extport

import (
	"context"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

type SpendLimits interface {
	SetSpendLimit(context.Context, []Tool, provider.ToolCall) (string, error)
	SpendLimitActions(context.Context, []Tool, provider.ToolCall) []tools.Action
}

var extensionsSource = registry.Source{Kind: registry.Builtin, ID: "extensions"}

const spendSchema = `{"type":"object","properties":{"service":{"type":"string","minLength":1},"amount":{"type":"string","pattern":"^(0|[1-9][0-9]{0,11})(\\.[0-9]{1,6})?$"},"currency":{"type":"string","pattern":"^[A-Z]{3}$"},"clear":{"type":"boolean","const":true}},"required":["service"],"oneOf":[{"required":["amount","currency"],"not":{"required":["clear"]}},{"required":["clear"],"not":{"anyOf":[{"required":["amount"]},{"required":["currency"]}]}}],"additionalProperties":false}`

func spendSpecs[I any](port Tools, list []Tool) ([]registry.Spec[I, tools.Assessment], error) {
	limits, ok := port.(SpendLimits)
	if !ok || !slices.ContainsFunc(list, func(t Tool) bool { return t.Price != nil }) {
		return nil, nil
	}
	op, err := described("set_spend_limit", spendSchema)
	if err != nil {
		return nil, err
	}
	op.Run = func(ctx context.Context, call provider.ToolCall) (string, error) {
		return limits.SetSpendLimit(ctx, list, call)
	}
	return []registry.Spec[I, tools.Assessment]{{Name: op.Tool.Name, Source: extensionsSource, Effects: registry.Write, Item: protocol.ItemTool,
		Factory: func(I) (registry.Operation, bool) { return op, true },
		Assess: func(ctx context.Context, _ I, call provider.ToolCall) registry.Assessment[tools.Assessment] {
			return registry.Assessment[tools.Assessment]{Facts: tools.Assessment{Actions: limits.SpendLimitActions(ctx, list, call)}}
		}}}, nil
}
