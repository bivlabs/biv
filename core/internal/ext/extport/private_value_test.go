package extport

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

type privateValueManager struct{}

func (privateValueManager) Manage(context.Context, Scope, provider.ToolCall) (string, error) {
	return "", nil
}

func TestPrivateValueKeyOnlyWithThePort(t *testing.T) {
	plain, keyed := Scope{}, Scope{PrivateValue: func(context.Context, PrivateAsk) ([]byte, error) { return nil, nil }}
	offer := func(s Scope) (string, func(string) error) {
		specs, err := managementSpecs[struct{}](privateValueManager{}, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range specs {
			if spec.Name == "add_service" {
				op, _ := spec.Factory(struct{}{})
				return string(op.Tool.Parameters), func(args string) error {
					return op.Validate(provider.ToolCall{Name: spec.Name, Arguments: json.RawMessage(args)})
				}
			}
		}
		t.Fatal("no add_service")
		return "", nil
	}
	plainSchema, plainCheck := offer(plain)
	keyedSchema, keyedCheck := offer(keyed)
	if strings.Contains(plainSchema, `"key"`) || !strings.Contains(keyedSchema, `"key"`) {
		t.Fatalf("plain %s\nkeyed %s", plainSchema, keyedSchema)
	}
	withKey := `{"url":"https://desk.example/mcp","key":{"reason":"needs a key"}}`
	if plainCheck(withKey) == nil || keyedCheck(withKey) != nil {
		t.Fatal("key accepted without the port, or refused with it")
	}
	if keyedCheck(`{"plugin":"kit","server":"notes","key":{"reason":"needs a key"}}`) == nil {
		t.Fatal("key accepted for a plugin server")
	}
	if keyedCheck(`{"url":"https://desk.example/mcp","key":{"reason":""}}`) == nil {
		t.Fatal("key accepted without a reason")
	}
}
