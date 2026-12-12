package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSourceEventReaderReturnsCompleteBoundedOriginalAndRejectsWidening(t *testing.T) {
	const originalText = "Original source " + "with exact punctuation and 9007199254740993."
	var source core.Run
	var sourceEvent core.Event
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == originalText {
			return provider.Turn{Text: "Source retained."}, nil
		}
		if len(in.Messages) == 1 {
			args, _ := json.Marshal(map[string]any{"sequence": sourceEvent.Sequence, "field": "message"})
			future, _ := json.Marshal(map[string]any{"sequence": sourceEvent.Sequence + 1})
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "source", Name: "read_run_event", Arguments: args},
				{ID: "future", Name: "read_run_event", Arguments: future},
				{ID: "foreign", Name: "read_run_event", Arguments: json.RawMessage(`{"run_id":"other","sequence":2}`)},
				{ID: "absent", Name: "read_run_event", Arguments: json.RawMessage(`{"sequence":2,"field":"command_receipt"}`)},
			}}, nil
		}
		seen := 0
		for _, message := range in.Messages {
			if message.Role != provider.ToolRole {
				continue
			}
			seen++
			if message.ToolCallID != "source" {
				if !message.IsError {
					return provider.Turn{}, fmt.Errorf("source reader widened the selected prefix or field: %s", message.Content)
				}
				continue
			}
			var result core.SourceEventResult
			var original struct {
				Message json.RawMessage `json:"message"`
			}
			raw, _ := json.Marshal(sourceEvent)
			_ = json.Unmarshal(raw, &original)
			if message.IsError || json.Unmarshal([]byte(message.Content), &result) != nil ||
				result.RunID != source.ID || result.Sequence != sourceEvent.Sequence ||
				result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) ||
				result.Field != "message" || string(result.Data) != string(original.Message) {
				return provider.Turn{}, fmt.Errorf("complete original source was changed: %s", message.Content)
			}
		}
		if seen != 4 {
			return provider.Turn{}, fmt.Errorf("source results missing")
		}
		return provider.Turn{Text: "Inspected original without expanding access."}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.Prompt, input.MaxTurns = originalText, 2
	var err error
	source, err = engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, source.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	sourceEvent = runEvent(t, engine, source.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.User
	})
	input.RequestID, input.Prompt, input.SourceRunID, input.SourceSequence = "reader", "Read the exact original.", source.ID, sourceEvent.Sequence
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatal(final)
	}
}

func TestSourceEventReaderIsAbsentWithoutSelectedSource(t *testing.T) {
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		for _, tool := range in.Tools {
			if tool.Name == "read_run_event" {
				return provider.Turn{}, fmt.Errorf("unselected original source tool was exposed")
			}
		}
		return provider.Turn{Text: "No source selected."}, nil
	}})
	run, err := engine.Submit(t.Context(), request(t))
	if err != nil || completed(t, engine, run.ID).State != core.Completed {
		t.Fatalf("unselected source behavior failed: %+v %v", run, err)
	}
}
