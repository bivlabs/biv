package desktoptools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
	"github.com/google/jsonschema-go/jsonschema"
)

const (
	apps    = "computer_apps"
	observe = "computer_observe"
	Act     = "computer_act"
)

var definitions = []provider.Tool{
	{Name: apps, Description: "List running apps by name and bundle ID, including apps Biv may not control.", Parameters: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)},
	{Name: observe, Description: "Observe one app window by bundle ID. Returns its picture and accessibility tree with refs.", Parameters: json.RawMessage(`{"type":"object","properties":{"app":{"type":"string","minLength":1}},"required":["app"],"additionalProperties":false}`)},
	{Name: Act, Description: "Act on an app window by bundle ID. Use an observed ref or screenshot pixel coordinates. Use text for a value, key name, or scroll direction (up, down, left, right). To drag, give x and y where to press and to_x and to_y where to let go, in the same screenshot pixels. A pixel click on a target with no label cannot be judged for irreversible effects.", Parameters: json.RawMessage(`{"type":"object","properties":{"app":{"type":"string","minLength":1},"ref":{"type":"string","minLength":1},"x":{"type":"integer","minimum":0},"y":{"type":"integer","minimum":0},"to_x":{"type":"integer","minimum":0},"to_y":{"type":"integer","minimum":0},"action":{"type":"string","enum":["press","set_value","type","key","scroll","click","drag"]},"text":{"type":"string"}},"required":["app","action"],"oneOf":[{"required":["ref"],"not":{"anyOf":[{"required":["x"]},{"required":["y"]}]}},{"required":["x","y"],"not":{"required":["ref"]}}],"additionalProperties":false}`)},
}

func Bind[I any](base registry.Snapshot[I, tools.Assessment], h *Handlers) (registry.Snapshot[I, tools.Assessment], error) {
	var specs []registry.Spec[I, tools.Assessment]
	for _, d := range definitions {
		var s jsonschema.Schema
		if err := json.Unmarshal(d.Parameters, &s); err != nil {
			return base, err
		}
		v, err := s.Resolve(nil)
		if err != nil {
			return base, err
		}
		effects := registry.Read
		if d.Name == Act {
			effects = registry.Write | registry.Irreversible
		}
		specs = append(specs, registry.Spec[I, tools.Assessment]{Name: d.Name, Source: registry.Source{Kind: registry.Builtin, ID: "computer"}, Effects: effects, Item: protocol.ItemTool, Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{Tool: d, Run: h.run, Validate: func(call provider.ToolCall) error {
				var obj map[string]any
				if err := json.Unmarshal(call.Arguments, &obj); err != nil || obj == nil {
					return tools.ErrArguments
				}
				if err := v.Validate(obj); err != nil {
					return fmt.Errorf("%w: %s: %v", tools.ErrArguments, d.Name, err)
				}
				if d.Name == Act {
					_, err := action(call)
					return err
				}
				return nil
			}}, true
		}})
	}
	var example I
	return base.Extend(example, specs...)
}

func action(call provider.ToolCall) (desktop.Action, error) {
	var a desktop.Action
	if _, _, err := dragCall(call); err != nil {
		return a, err
	}
	if err := json.Unmarshal(call.Arguments, &a); err != nil {
		return a, err
	}
	switch a.Action {
	case desktop.Key:
		a.Key, a.Text = a.Text, ""
		if a.Key == "" {
			return a, fmt.Errorf("%w: specify the key in text", tools.ErrArguments)
		}
	case desktop.Scroll:
		switch strings.ToLower(a.Text) {
		case "up":
			a.DeltaY = 1
		case "down":
			a.DeltaY = -1
		case "left":
			a.DeltaX = 1
		case "right":
			a.DeltaX = -1
		default:
			return a, fmt.Errorf("%w: specify a scroll direction in text", tools.ErrArguments)
		}
		a.Text = ""
	}
	return a, nil
}

func (h *Handlers) Assess(ctx context.Context, c provider.ToolCall) (context.Context, tools.Assessment, error) {
	if c.Name != Act {
		return ctx, tools.Assessment{}, nil
	}
	d, isDrag, err := dragCall(c)
	if err != nil {
		return ctx, tools.Assessment{}, err
	}
	if isDrag {
		return h.assessDrag(ctx, d)
	}
	a, err := action(c)
	if err != nil {
		return ctx, tools.Assessment{}, err
	}
	client, err := h.authorize(ctx, a.App, true)
	if err != nil {
		return ctx, tools.Assessment{}, err
	}
	target, err := client.Resolve(ctx, a)
	if err != nil {
		return ctx, tools.Assessment{}, err
	}
	if target.BundleID != a.App {
		return ctx, tools.Assessment{}, fmt.Errorf("the target app changed; nothing ran")
	}
	return context.WithValue(ctx, targetKey{}, target), assessment(target), nil
}
