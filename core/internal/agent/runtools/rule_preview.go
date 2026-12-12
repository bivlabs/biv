package runtools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

const previewApprovalsMaxSteps = 20

func BindApprovalPreview[I any](base registry.Snapshot[I, tools.Assessment], preview func(context.Context, []provider.ToolCall) any) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "preview_approvals"
	parse := func(call provider.ToolCall) ([]provider.ToolCall, error) {
		var args struct {
			Steps []struct {
				Tool      string          `json:"tool"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"steps"`
		}
		bad := fmt.Errorf("%w: steps must be 1 to %d objects of tool and arguments", tools.ErrArguments, previewApprovalsMaxSteps)
		decoder := json.NewDecoder(bytes.NewReader(call.Arguments))
		decoder.DisallowUnknownFields()
		if call.Name != name || decoder.Decode(&args) != nil || len(args.Steps) == 0 || len(args.Steps) > previewApprovalsMaxSteps {
			return nil, bad
		}
		steps := make([]provider.ToolCall, 0, len(args.Steps))
		for i, step := range args.Steps {
			raw := bytes.TrimSpace(step.Arguments)
			if step.Tool == "" || len(raw) == 0 || raw[0] != '{' {
				return nil, bad
			}
			steps = append(steps, provider.ToolCall{ID: fmt.Sprintf("%s.%d", call.ID, i+1), Name: step.Tool, Arguments: raw})
		}
		return steps, nil
	}
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Read,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: "Use when the user asks what you would need their yes for, or whether planned steps would ask them, before doing them. " +
					"This checks each planned step against the approval rules without running, recording or asking anything. " +
					"Each step comes back as runs (runs without asking), asks (needs the user's yes), refused (would not run) or checked_when_run (decided only when it runs). " +
					"In your answer name every step listed in asks by what it does and its targets, name each refused step with why, and say that nothing ran. " +
					"If hooks is true, say the project's own checks may still change an ask. Never say a step runs without asking unless its handling is runs.",
					Parameters: json.RawMessage(`{"type":"object","properties":{"steps":{"type":"array","minItems":1,"maxItems":20,"items":{"type":"object","properties":{"tool":{"type":"string"},"arguments":{"type":"object"}},"required":["tool","arguments"],"additionalProperties":false}}},"required":["steps"],"additionalProperties":false}`)},
				Validate: func(call provider.ToolCall) error { _, err := parse(call); return err },
				Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					steps, err := parse(call)
					if err != nil {
						return "", err
					}
					raw, err := json.Marshal(preview(ctx, steps))
					return string(raw), err
				},
			}, true
		},
	})
}
