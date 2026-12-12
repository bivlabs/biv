package runtools

import (
	"context"
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

func BindLanguage[I any](base registry.Snapshot[I, tools.Assessment], set func(context.Context, string) error) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "language_set"
	parse := func(call provider.ToolCall) (string, error) {
		var args map[string]string
		if call.Name != name || json.Unmarshal(call.Arguments, &args) != nil || len(args) != 1 ||
			(args["language"] != "ko" && args["language"] != "en") {
			return "", tools.ErrArguments
		}
		return args["language"], nil
	}
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Write,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: "When the user asks to switch Biv's display language, choose Korean (ko) or English (en). Takes effect on the next turn.",
					Parameters: json.RawMessage(`{"type":"object","properties":{"language":{"type":"string","enum":["ko","en"]}},"required":["language"],"additionalProperties":false}`)},
				Validate: func(call provider.ToolCall) error { _, err := parse(call); return err },
				Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					language, err := parse(call)
					if err != nil {
						return "", err
					}
					if err := set(ctx, language); err != nil {
						return "", err
					}
					return `{"saved":true}`, nil
				},
			}, true
		},
	})
}
