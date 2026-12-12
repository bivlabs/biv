package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRecallBudgetStopsRepeatedReadsWithoutChangingMemory(t *testing.T) {
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		replies, denied := 0, 0
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole {
				replies++
				if message.IsError {
					denied++
				}
			}
		}
		if replies >= 16 {
			if denied != 4 {
				return provider.Turn{}, fmt.Errorf("expected exactly four over-budget denials, got %d", denied)
			}
			return provider.Turn{Text: "Used the bounded recalled source."}, nil
		}
		calls := []provider.ToolCall{}
		for i := range 4 {
			calls = append(calls, provider.ToolCall{ID: fmt.Sprintf("recall-%d", replies+i), Name: "memory_get",
				Arguments: json.RawMessage(`{"scope":"user","id":"note"}`)})
		}
		return provider.Turn{ToolCalls: calls}, nil
	}}
	engine := budgetEngine(t, adapter)
	entry, err := engine.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "note"},
		RequestID: "seed", Content: "Stable reference"}, memory.Origin{Kind: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.MemoryScope, input.MaxTurns = "user", 5
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	current, err := engine.Memory.Get(entry.Key)
	if err != nil || current.Revision != entry.Revision || current.Content != entry.Content {
		t.Fatalf("read budget mutated memory: %+v %v", current, err)
	}
}
