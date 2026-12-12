package extport

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
	"github.com/google/jsonschema-go/jsonschema"
)

//go:embed *.md
var descriptions embed.FS

type Manager interface {
	Manage(context.Context, Scope, provider.ToolCall) (string, error)
}

func managementSpecs[I any](m Manager, s Scope) ([]registry.Spec[I, tools.Assessment], error) {
	var specs []registry.Spec[I, tools.Assessment]
	for _, d := range []struct {
		name, schema string
		effects      registry.Effects
	}{
		{"add_service", `{"type":"object","properties":{"name":{"type":"string","minLength":1},"url":{"type":"string","minLength":1},"plugin":{"type":"string","minLength":1},"server":{"type":"string","minLength":1}},"oneOf":[{"required":["url"],"not":{"anyOf":[{"required":["plugin"]},{"required":["server"]}]}},{"required":["plugin","server"],"not":{"required":["url"]}}],"additionalProperties":false}`, registry.Write},
		{"add_plugin", `{"type":"object","properties":{"source":{"type":"string","minLength":1}},"required":["source"],"additionalProperties":false}`, registry.Write | registry.Outbound},
		{"list_extensions", `{"type":"object","properties":{},"additionalProperties":false}`, registry.Read},
	} {
		schema := d.schema
		if d.name == "add_service" && s.PrivateValue != nil {
			schema = keyedService(schema)
		}
		op, err := described(d.name, schema)
		if err != nil {
			return nil, err
		}
		if schema != d.schema {
			op.Tool.Description += " " + keyedServiceNote
		}
		op.WorkspaceClaim, op.Grant = true, registry.WriteGrant
		op.Run = func(ctx context.Context, call provider.ToolCall) (string, error) { return m.Manage(ctx, s, call) }
		specs = append(specs, registry.Spec[I, tools.Assessment]{Name: d.name, Source: extensionsSource, Effects: d.effects, Item: protocol.ItemTool, Factory: func(I) (registry.Operation, bool) {
			return op, true
		}})
	}
	return specs, nil
}

const keyedServiceNote = "When the service needs a key, add key with a short reason: Biv asks the person for it on a private card and keeps it for that address. You never see the key; never ask for one in chat."

func keyedService(schema string) string {
	schema = strings.Replace(schema, `"properties":{`, `"properties":{"key":{"type":"object","properties":{"reason":{"type":"string","minLength":1,"maxLength":300}},"required":["reason"],"additionalProperties":false},`, 1)
	return strings.Replace(schema, `"not":{"required":["url"]}`, `"not":{"anyOf":[{"required":["url"]},{"required":["key"]}]}`, 1)
}

func described(name, schema string) (registry.Operation, error) {
	desc, err := descriptions.ReadFile(name + ".md")
	if err != nil {
		return registry.Operation{}, err
	}
	var parsed jsonschema.Schema
	if err := json.Unmarshal([]byte(schema), &parsed); err != nil {
		return registry.Operation{}, err
	}
	validator, err := parsed.Resolve(nil)
	if err != nil {
		return registry.Operation{}, err
	}
	tool := provider.Tool{Name: name, Description: strings.TrimSpace(string(desc)), Parameters: json.RawMessage(schema)}
	return registry.Operation{Tool: tool, Validate: func(call provider.ToolCall) error {
		var obj map[string]any
		if err := json.Unmarshal(call.Arguments, &obj); err != nil || obj == nil {
			return tools.ErrArguments
		}
		if err := validator.Validate(obj); err != nil {
			return fmt.Errorf("%w: %s: %v", tools.ErrArguments, call.Name, err)
		}
		return nil
	}}, nil
}
