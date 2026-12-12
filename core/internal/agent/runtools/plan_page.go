package runtools

import (
	"context"
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

func BindPlanPage[I any](base registry.Snapshot[I, tools.Assessment]) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "show_plan_page"
	parse := func(call provider.ToolCall) (string, error) {
		var args map[string]string
		if call.Name != name || json.Unmarshal(call.Arguments, &args) != nil || len(args) != 1 ||
			provider.PlanPage(provider.Name(args["provider"])) == "" {
			return "", tools.ErrArguments
		}
		return args["provider"], nil
	}
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Read,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: "Use only when the user asks to buy, upgrade or change their subscription plan, or for more use than their plan gives; never on your own. " +
					"Biv never buys or changes a plan and never opens a browser: this shows the plan's official page on the user's screen with a key to copy its address. " +
					"provider is the subscription they mean: openai for ChatGPT, anthropic for Claude. Then say in one line that they change the plan themselves on that page.",
					Parameters: json.RawMessage(`{"type":"object","properties":{"provider":{"type":"string","enum":["openai","anthropic"]}},"required":["provider"],"additionalProperties":false}`)},
				Validate: func(call provider.ToolCall) error { _, err := parse(call); return err },
				Run: func(_ context.Context, call provider.ToolCall) (string, error) {
					plan, err := parse(call)
					if err != nil {
						return "", err
					}
					raw, err := json.Marshal(struct {
						Provider string `json:"provider"`
						Address  string `json:"address"`
						Shown    string `json:"shown"`
					}{plan, provider.PlanPage(provider.Name(plan)), "copy_key_on_screen"})
					return string(raw), err
				},
			}, true
		},
	})
}
