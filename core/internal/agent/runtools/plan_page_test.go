package runtools_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestPlanPageAnswersOnlyAKnownSubscriptionsAddress(t *testing.T) {
	snap, err := runtools.BindPlanPage(registry.New[struct{}, tools.Assessment]().Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snap.Bind(struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(args string) provider.ToolCall {
		return provider.ToolCall{ID: "call", Name: "show_plan_page", Arguments: json.RawMessage(args)}
	}
	for _, args := range []string{`{}`, `{"provider":"other"}`, `{"provider":"openai","buy":"yes"}`, `{"provider":1}`} {
		if err := bound.Validate(call(args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", args, err)
		}
	}
	for name, address := range map[string]string{"openai": provider.ChatGPTPlanPage, "anthropic": provider.ClaudePlanPage} {
		out, err := bound.Execute(t.Context(), call(`{"provider":"`+name+`"}`))
		var got struct{ Provider, Address string }
		if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Provider != name || got.Address != address {
			t.Fatalf("%s: %s %v", name, out, err)
		}
	}
}
