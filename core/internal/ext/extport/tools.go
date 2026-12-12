package extport

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
	"github.com/google/jsonschema-go/jsonschema"
)

type Tool struct {
	Definition  provider.Tool `json:"definition"`
	Server      string        `json:"server"`
	Fingerprint string        `json:"fingerprint"`
	RemoteName  string        `json:"remote_name"`
	Destructive bool          `json:"destructive,omitempty"`
	Price       *spend.Amount `json:"price,omitempty"`
}

type Scope struct {
	Language                   string
	Thread, Workspace, DataDir string
	Write                      bool
	HookLoader                 Hooks
	Unattended                 bool
	Question                   func(context.Context, provider.ToolCall) (string, error)
	Notice                     func(protocol.ExtensionNotice, string) error
	PrivateValue               func(context.Context, PrivateAsk) ([]byte, error)
}

type PrivateAsk struct {
	CallID, Where, Reason string
}

type Tools interface {
	Offer(context.Context, Scope, string) ([]Tool, string, error)
	Call(context.Context, Scope, Tool, provider.ToolCall) (string, error)
}

const Refresh = "ext_offer_refreshed"
const snapshot = "ext_offer_snapshot"

type History struct {
	thread, digest string
	pending        bool
}

func (h *History) Observe(thread, kind, digest string) {
	switch kind {
	case snapshot, Refresh:
		*h = History{thread, digest, kind == Refresh}
	case "context_compacted":
		if h.thread == thread {
			h.pending = false
		}
	}
}

func Bind[I any](ctx context.Context, base registry.Snapshot[I, tools.Assessment], port Tools, scope Scope, h History, refresh bool, force *string, record func(string, string) error) (registry.Snapshot[I, tools.Assessment], error) {
	if h.thread != scope.Thread {
		h = History{}
	}
	digest := h.digest
	if refresh {
		digest = ""
	}
	list, id, err := port.Offer(ctx, scope, digest)
	if err != nil {
		return base, err
	}
	next, err := extend(base, port, scope, list)
	if err != nil {
		return base, err
	}
	if id == "" || digest != "" && digest != id {
		return base, fmt.Errorf("invalid outside tool snapshot identity")
	}
	if digest == "" {
		kind := snapshot
		if h.digest != "" && refresh {
			kind, h.pending = Refresh, true
		}
		if err := record(kind, id); err != nil {
			return base, err
		}
	}
	if h.pending {
		*force = Refresh
	}
	return next, nil
}

func extend[I any](base registry.Snapshot[I, tools.Assessment], port Tools, scope Scope, list []Tool) (registry.Snapshot[I, tools.Assessment], error) {
	var specs []registry.Spec[I, tools.Assessment]
	if m, ok := port.(Manager); ok && scope.Write {
		var err error
		specs, err = managementSpecs[I](m, scope)
		if err != nil {
			return base, err
		}
	}
	for _, t := range list {
		var schema jsonschema.Schema
		if err := json.Unmarshal(t.Definition.Parameters, &schema); err != nil {
			return base, fmt.Errorf("%s input schema: %w", t.Definition.Name, err)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			return base, fmt.Errorf("%s input schema: %w", t.Definition.Name, err)
		}
		spec := registry.Spec[I, tools.Assessment]{Name: t.Definition.Name, Effects: registry.Outbound, Item: protocol.ItemTool,
			Source: registry.Source{Kind: registry.MCP, ID: t.Server, Fingerprint: t.Fingerprint},
			Factory: func(I) (registry.Operation, bool) {
				return registry.Operation{Tool: t.Definition, Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					return port.Call(ctx, scope, t, call)
				}, Validate: func(call provider.ToolCall) error {
					var args map[string]any
					if err := json.Unmarshal(call.Arguments, &args); err != nil || args == nil {
						return fmt.Errorf("%w: %s needs an argument object", tools.ErrArguments, call.Name)
					}
					if err := resolved.Validate(args); err != nil {
						return fmt.Errorf("%w: %s: %v", tools.ErrArguments, call.Name, err)
					}
					return nil
				}}, true
			}}
		if t.Destructive {
			spec.Effects |= registry.Irreversible
		}
		specs = append(specs, spec)
	}
	limits, err := spendSpecs[I](port, list)
	if err != nil {
		return base, err
	}
	specs = append(specs, limits...)
	var example I
	return base.Extend(example, specs...)
}

func Assess(b *registry.Bound[tools.Assessment], base func(context.Context, provider.ToolCall) tools.Assessment) func(context.Context, provider.ToolCall) tools.Assessment {
	return func(ctx context.Context, call provider.ToolCall) tools.Assessment {
		a := base(ctx, call)
		op, err := b.Resolve(call.Name)
		if err == nil && op.Source.Kind == registry.MCP {
			action := tools.Action{Class: "mcp_call", Summary: "Call outside tool " + call.Name, Targets: []tools.ActionTarget{{Kind: "server", Value: op.Source.ID}, {Kind: "fingerprint", Value: op.Source.Fingerprint}}}
			a.Actions = append(a.Actions, action)
			if op.Effects&registry.Irreversible != 0 {
				action.Class, action.Summary = "mcp_destructive", "Run destructive outside tool "+call.Name
				a.Actions = append(a.Actions, action)
			}
		}
		if err == nil && op.Source == extensionsSource && op.Assess != nil {
			a.Actions = append(a.Actions, op.Assess(ctx, call).Facts.Actions...)
		}
		return a
	}
}

type trustQuestionKey struct{}

func WithTrustQuestion(ctx context.Context, n protocol.ExtensionNotice) context.Context {
	return context.WithValue(ctx, trustQuestionKey{}, &n)
}

func QuestionNotice(ctx context.Context) *protocol.ExtensionNotice {
	n, _ := ctx.Value(trustQuestionKey{}).(*protocol.ExtensionNotice)
	return n
}
