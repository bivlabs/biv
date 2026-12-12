package runtools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestChooseModelPassesOnlyAKnownAskWithItsCallID(t *testing.T) {
	var asks []modelroster.Ask
	var ids []string
	snap, err := runtools.BindChooseModel(registry.New[struct{}, tools.Assessment]().Snapshot(),
		func(_ context.Context, callID string, ask modelroster.Ask) (modelroster.ChoiceResult, error) {
			asks, ids = append(asks, ask), append(ids, callID)
			return modelroster.ChoiceResult{Result: "changed", Provider: "openai", Model: "gpt-6.1-mini", Scope: ask.Scope, Applies: "next_turn"}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snap.Bind(struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(id, args string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: "choose_model", Arguments: json.RawMessage(args)}
	}
	for _, args := range []string{
		`{"profile":"cheap","scope":"conversation"}`, `{"scope":"conversation"}`, `{"profile":"fast"}`,
		`{"profile":"fast","model":"x","scope":"always"}`, `{"profile":"fast","scope":"forever"}`,
		`{"model":"","scope":"always"}`, `{"profile":"fast","scope":"always","effort":"high"}`, `{"profile":1,"scope":"always"}`,
	} {
		if err := bound.Validate(call("bad", args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", args, err)
		}
		if _, err := bound.Execute(t.Context(), call("bad", args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s ran: %v", args, err)
		}
	}
	out, err := bound.Execute(t.Context(), call("call-1", `{"profile":"fast","scope":"always"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got modelroster.ChoiceResult
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Result != "changed" || got.Model != "gpt-6.1-mini" || got.Applies != "next_turn" {
		t.Fatalf("result %s: %v", out, err)
	}
	if _, err := bound.Execute(t.Context(), call("call-2", `{"model":"gpt-6.1-sol","scope":"conversation"}`)); err != nil {
		t.Fatal(err)
	}
	want := []modelroster.Ask{{Profile: "fast", Scope: "always"}, {Model: "gpt-6.1-sol", Scope: "conversation"}}
	if len(asks) != 2 || asks[0] != want[0] || asks[1] != want[1] || ids[0] != "call-1" || ids[1] != "call-2" {
		t.Fatalf("asks %+v ids %v", asks, ids)
	}
}

func TestChooseModelPassesASwitchAskAlone(t *testing.T) {
	var asks []modelroster.Ask
	snap, err := runtools.BindChooseModel(registry.New[struct{}, tools.Assessment]().Snapshot(),
		func(_ context.Context, _ string, ask modelroster.Ask) (modelroster.ChoiceResult, error) {
			asks = append(asks, ask)
			return modelroster.ChoiceResult{Result: "changed", Switch: ask.Switch, Scope: ask.Scope, Applies: "next_turn"}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snap.Bind(struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(args string) provider.ToolCall {
		return provider.ToolCall{ID: "switch", Name: "choose_model", Arguments: json.RawMessage(args)}
	}
	for _, args := range []string{
		`{"switch":"maybe","scope":"always"}`, `{"switch":"","scope":"conversation"}`, `{"switch":"allow"}`,
		`{"switch":"allow","model":"x","scope":"always"}`, `{"switch":"stop","effort":"high","scope":"always"}`,
	} {
		if err := bound.Validate(call(args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", args, err)
		}
	}
	for _, args := range []string{`{"switch":"allow","scope":"conversation"}`, `{"switch":"stop","scope":"always"}`} {
		if _, err := bound.Execute(t.Context(), call(args)); err != nil {
			t.Fatal(err)
		}
	}
	if len(asks) != 2 || asks[0] != (modelroster.Ask{Switch: "allow", Scope: "conversation"}) || asks[1] != (modelroster.Ask{Switch: "stop", Scope: "always"}) {
		t.Fatalf("asks %+v", asks)
	}
}

func TestChooseModelPassesAnEffortAskAlone(t *testing.T) {
	var asks []modelroster.Ask
	snap, err := runtools.BindChooseModel(registry.New[struct{}, tools.Assessment]().Snapshot(),
		func(_ context.Context, _ string, ask modelroster.Ask) (modelroster.ChoiceResult, error) {
			asks = append(asks, ask)
			return modelroster.ChoiceResult{Result: "changed", Effort: "high", Scope: ask.Scope, Applies: "next_turn"}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snap.Bind(struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(args string) provider.ToolCall {
		return provider.ToolCall{ID: "effort", Name: "choose_model", Arguments: json.RawMessage(args)}
	}
	for _, args := range []string{
		`{"effort":"","scope":"always"}`, `{"effort":"HIGH","scope":"always"}`, `{"effort":"high","model":"x"}`,
		`{"effort":"high","profile":"fast","scope":"always"}`, `{"effort":"` + strings.Repeat("h", 65) + `","scope":"always"}`,
	} {
		if err := bound.Validate(call(args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", args, err)
		}
	}
	for _, effort := range []string{"highest", "lowest", "default", "xhigh"} {
		if _, err := bound.Execute(t.Context(), call(`{"effort":"`+effort+`","scope":"conversation"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if len(asks) != 4 || asks[0] != (modelroster.Ask{Effort: "highest", Scope: "conversation"}) || asks[3].Effort != "xhigh" {
		t.Fatalf("asks %+v", asks)
	}
}
