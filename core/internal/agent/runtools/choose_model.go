package runtools

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

func BindChooseModel[I any](base registry.Snapshot[I, tools.Assessment], choose func(ctx context.Context, callID string, ask modelroster.Ask) (modelroster.ChoiceResult, error)) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "choose_model"
	parse := func(call provider.ToolCall) (modelroster.Ask, error) {
		var args map[string]string
		if call.Name != name || json.Unmarshal(call.Arguments, &args) != nil {
			return modelroster.Ask{}, tools.ErrArguments
		}
		ask := modelroster.Ask{Profile: args["profile"], Model: args["model"], Plan: args["plan"], Effort: args["effort"], Switch: args["switch"], Scope: args["scope"]}
		_, profile := args["profile"]
		_, model := args["model"]
		_, plan := args["plan"]
		_, effort := args["effort"]
		_, change := args["switch"]
		kinds := 0
		for _, named := range []bool{profile, model, plan, effort, change} {
			if named {
				kinds++
			}
		}
		if len(args) != 2 || kinds != 1 || (ask.Scope != "conversation" && ask.Scope != "always") ||
			(profile && !slices.Contains([]string{"fast", "deep", "vision", "default"}, ask.Profile)) ||
			(model && (ask.Model == "" || len(ask.Model) > modelroster.MaxModelBytes)) ||
			(plan && !slices.Contains([]string{modelroster.PlanClaude, modelroster.PlanChatGPT, modelroster.PlanOther}, ask.Plan)) ||
			(effort && !modelroster.ValidEffort(ask.Effort)) ||
			(change && ask.Switch != modelroster.SwitchAllow && ask.Switch != modelroster.SwitchStop) {
			return modelroster.Ask{}, tools.ErrArguments
		}
		return ask, nil
	}
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Write,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: "Use only when the user asks which model or plan Biv uses, how hard it thinks, or whether it may move the work to their other plan; never on your own. " +
					"For a model: a faster one, a deeper one, one able to see pictures, back to the default, or a model they name. " +
					"For a plan without a model: plan claude or chatgpt when they ask to use that plan for the work now, other for the plan this conversation is not on. " +
					"For thinking on the same model: effort highest when they ask to think harder, lowest when they ask to answer quicker, default when they want normal thinking again, or a level they name; effort never changes the model. " +
					"Switch only lets Biv move the work later, when this plan runs low: allow when they say it may, stop when they want the work to stay where it is; it never moves the work now. " +
					"Scope always only when they say from now on, otherwise conversation. The change applies from the next request, not this one; say so in one line with what the result names. " +
					"If the result's reason is sign_in_needed, tell them to connect that plan with /login. " +
					"If their words fit none of these, do not call; say why.",
					Parameters: json.RawMessage(`{"type":"object","properties":{"profile":{"type":"string","enum":["fast","deep","vision","default"]},"model":{"type":"string","maxLength":256},"plan":{"type":"string","enum":["claude","chatgpt","other"]},"effort":{"type":"string","maxLength":64},"switch":{"type":"string","enum":["allow","stop"]},"scope":{"type":"string","enum":["conversation","always"]}},"required":["scope"],"additionalProperties":false}`)},
				Validate: func(call provider.ToolCall) error { _, err := parse(call); return err },
				Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					ask, err := parse(call)
					if err != nil {
						return "", err
					}
					result, err := choose(ctx, call.ID, ask)
					if err != nil {
						return "", err
					}
					raw, err := json.Marshal(result)
					return string(raw), err
				},
			}, true
		},
	})
}
