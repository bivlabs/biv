package runtools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	p "github.com/bivlabs/biv/core/protocol"
)

var ErrConversationName = errors.New("the name must be one line of at most 120 characters with no control characters; ask the person for a shorter name")

func BindNameConversation[I any](base registry.Snapshot[I, tools.Assessment], rename func(ctx context.Context, callID, name string) error) (registry.Snapshot[I, tools.Assessment], error) {
	const name = "name_conversation"
	parse := func(call provider.ToolCall) (string, error) {
		var args map[string]string
		if call.Name != name || json.Unmarshal(call.Arguments, &args) != nil || len(args) != 1 {
			return "", tools.ErrArguments
		}
		value, ok := args["name"]
		if !ok {
			return "", tools.ErrArguments
		}
		value = strings.TrimSpace(value)
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) > 120 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "", ErrConversationName
		}
		return value, nil
	}
	var example I
	return base.Extend(example, registry.Spec[I, tools.Assessment]{
		Name: name, Source: registry.Source{Kind: registry.Builtin, ID: "loop"}, Item: p.ItemTool, Effects: registry.Write,
		Factory: func(I) (registry.Operation, bool) {
			return registry.Operation{
				Tool: provider.Tool{Name: name, Description: "Use only when the user asks to name or rename this conversation, with the name they gave; never on your own. An empty name brings back the automatic title.",
					Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","maxLength":120}},"required":["name"],"additionalProperties":false}`)},
				Validate: func(call provider.ToolCall) error {
					if _, err := parse(call); errors.Is(err, tools.ErrArguments) {
						return err
					}
					return nil
				},
				Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
					value, err := parse(call)
					if err != nil {
						return "", err
					}
					if err := rename(ctx, call.ID, value); err != nil {
						return "", err
					}
					return `{"saved":true}`, nil
				},
			}, true
		},
	})
}
