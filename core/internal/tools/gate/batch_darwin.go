package gate

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func (g Gate) InvokeFileBatch(ctx context.Context, p Policy, call provider.ToolCall, ex tools.Executor, receipts []tools.CreationReceipt, trash tools.BatchTrash) (Result, error) {
	g.BindConfirmations = true
	g.Ports.Validate = func(c provider.ToolCall) error {
		if c.Name != "file_batch" {
			return tools.ErrArguments
		}
		return nil
	}
	g.Ports.WorkspaceGrant = func(string) registry.Grant { return registry.WriteGrant }
	g.Ports.Run = func(context.Context, provider.ToolCall) (string, error) { return "", tools.ErrPermission }
	g = g.withNativeBatch(ex, receipts, trash)
	return g.Invoke(ctx, p, call)
}

func (g Gate) withNativeBatch(ex tools.Executor, receipts []tools.CreationReceipt, trash tools.BatchTrash) Gate {
	g.prepare = func(_ context.Context, effective provider.ToolCall) (*Confirmation, error) {
		b, err := ex.PrepareBatchAction(effective, receipts, trash)
		if err != nil {
			return nil, err
		}
		action, state := b.Confirmation()
		return &Confirmation{State: state, Danger: tools.Danger{Action: action}, owned: !b.NeedsOwner(),
			Check: func(context.Context) error {
				if err := b.Recheck(); err != nil {
					return errors.Join(ErrTargetChanged, err)
				}
				return nil
			},
			apply: func(ctx context.Context) (string, error) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				out, err := b.Apply(b.NeedsOwner(), trash)
				raw, encErr := json.Marshal(out)
				return string(raw), errors.Join(err, encErr)
			}}, nil
	}
	return g
}

func BindBatch[I any](base registry.Snapshot[I, tools.Assessment], ex tools.Executor, trash tools.BatchTrash, attendance protocol.Attendance) (registry.Snapshot[I, tools.Assessment], func(Gate) Gate, error) {
	if !ex.Policy.Write {
		return base, nil, nil
	}
	if trash == nil {
		trash = tools.SystemTrash()
	}
	def := provider.Tool{Name: "file_batch", Description: "Move named workspace files to new destinations or Trash. List each source once; omit destination for Trash. The confirmed batch stops if a target changes.", Parameters: json.RawMessage(`{"type":"object","properties":{"targets":{"type":"array","minItems":1,"items":{"type":"object","properties":{"source":{"type":"string"},"destination":{"type":"string"}},"required":["source"],"additionalProperties":false}}},"required":["targets"],"additionalProperties":false}`)}
	var example I
	next, err := base.Extend(example, registry.Spec[I, tools.Assessment]{Name: def.Name, Source: registry.Source{Kind: registry.Builtin, ID: "workspace"}, Effects: registry.Write | registry.Irreversible, Item: protocol.ItemTool, Factory: func(I) (registry.Operation, bool) {
		return registry.Operation{Tool: def, Grant: registry.WriteGrant, WorkspaceClaim: true, Validate: func(call provider.ToolCall) error {
			if call.Name != def.Name {
				return tools.ErrArguments
			}
			return nil
		}, Run: func(context.Context, provider.ToolCall) (string, error) { return "", tools.ErrPermission }}, true
	}})
	return next, func(g Gate) Gate {
		g = g.withNativeBatch(ex, nil, trash)
		g.batchReview, g.batchUnbound = attendance == protocol.Unattended, attendance == ""
		return g
	}, err
}
