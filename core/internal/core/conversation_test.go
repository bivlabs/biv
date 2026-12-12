package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestConversationRecallReturnsOriginalNeighborsAndRejectsOtherWorkspace(t *testing.T) {
	const decision = "Cedar delivery uses reports/local.txt, title LOCAL, retries 2."
	var original, other core.Run
	var selected core.ConversationMatch
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[0].Content
		if prompt == decision || prompt == "Cedar private-other-workspace" {
			return provider.Turn{Text: "The recorded decision is retained in this original conversation."}, nil
		}
		last := in.Messages[len(in.Messages)-1]
		switch last.Role {
		case provider.User:
			if strings.Contains(in.System, decision) {
				return provider.Turn{}, fmt.Errorf("original source leaked through injected context")
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "search", Name: "conversation_search",
				Arguments: json.RawMessage(`{"query":"Cedar","limit":4}`)}}}, nil
		case provider.ToolRole:
			switch last.ToolCallID {
			case "search":
				var result core.ConversationSearch
				if err := json.Unmarshal([]byte(last.Content), &result); err != nil || last.IsError ||
					!result.Complete || len(result.Matches) != 1 || result.Matches[0].RunID != original.ID ||
					result.Matches[0].Role != provider.User || result.Matches[0].Excerpt != decision {
					return provider.Turn{}, fmt.Errorf("search lost scope or original source: %s", last.Content)
				}
				selected = result.Matches[0]
				args, _ := json.Marshal(map[string]any{"run_id": selected.RunID, "sequence": selected.Sequence,
					"sha256": selected.SHA256, "before": 1, "after": 2})
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "conversation_read", Arguments: args}}}, nil
			case "read":
				var result core.ConversationRead
				if err := json.Unmarshal([]byte(last.Content), &result); err != nil || last.IsError ||
					result.RunID != original.ID || result.SessionID != original.SessionID || len(result.Records) < 3 {
					return provider.Turn{}, fmt.Errorf("exact read lost neighbors or session: %s", last.Content)
				}
				found := false
				for _, record := range result.Records {
					if fmt.Sprintf("%x", sha256.Sum256(record.Event)) != record.SHA256 {
						return provider.Turn{}, fmt.Errorf("source hash is not the exact returned event")
					}
					if record.Sequence == selected.Sequence {
						var event core.Event
						if json.Unmarshal(record.Event, &event) != nil || record.SHA256 != selected.SHA256 ||
							event.Message == nil || event.Message.Content != decision {
							return provider.Turn{}, fmt.Errorf("center differs from original")
						}
						found = true
					}
				}
				if !found {
					return provider.Turn{}, fmt.Errorf("center event missing")
				}
				foreign, _ := json.Marshal(map[string]any{"run_id": other.ID, "sequence": selected.Sequence})
				wrong, _ := json.Marshal(map[string]any{"run_id": selected.RunID, "sequence": selected.Sequence, "sha256": strings.Repeat("0", 64)})
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "foreign", Name: "conversation_read", Arguments: foreign},
					{ID: "wrong", Name: "conversation_read", Arguments: wrong},
				}}, nil
			case "wrong":
				errors := 0
				for _, message := range in.Messages {
					if message.ToolCallID == "foreign" || message.ToolCallID == "wrong" {
						if !message.IsError || strings.Contains(message.Content, "private-other-workspace") {
							return provider.Turn{}, fmt.Errorf("foreign or changed source was exposed")
						}
						errors++
					}
				}
				if errors != 2 {
					return provider.Turn{}, fmt.Errorf("missing boundary replies")
				}
				return provider.Turn{Text: "Retrieved the exact earlier decision and its original context."}, nil
			}
		}
		return provider.Turn{}, fmt.Errorf("unexpected recall stage")
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.Prompt, input.MaxTurns = decision, 6
	var err error
	original, err = engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, original.ID).State != core.Completed {
		t.Fatalf("seed failed: %v", err)
	}
	foreign := input
	foreign.RequestID, foreign.Workspace, foreign.Prompt = "foreign", t.TempDir(), "Cedar private-other-workspace"
	other, err = engine.Submit(t.Context(), foreign)
	if err != nil || completed(t, engine, other.ID).State != core.Completed {
		t.Fatalf("foreign seed failed: %v", err)
	}
	input.RequestID, input.Prompt, input.MemoryScope = "recall", "Recall the earlier project decision.", "workspace"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("source retrieval failed: %+v", final)
	}
}

func TestConversationRecallRequiresScopeAndBoundedInputs(t *testing.T) {
	for _, scope := range []string{"", "user", "workspace"} {
		t.Run("scope-"+scope, func(t *testing.T) {
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if len(in.Messages) == 1 {
					count := 0
					for _, tool := range in.Tools {
						if strings.HasPrefix(tool.Name, "conversation_") {
							count++
						}
					}
					if (count == 2) != (scope == "workspace") {
						return provider.Turn{}, fmt.Errorf("conversation tool scope mismatch")
					}
					args := json.RawMessage(`{"query":"private"}`)
					if scope == "workspace" {
						args = json.RawMessage(`{"query":"private","limit":21}`)
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{
						{ID: "invalid", Name: "conversation_search", Arguments: args},
						{ID: "bounds", Name: "conversation_read", Arguments: json.RawMessage(`{"run_id":"other","sequence":1,"before":5}`)},
					}}, nil
				}
				for _, message := range in.Messages {
					if message.Role == provider.ToolRole && !message.IsError {
						return provider.Turn{}, fmt.Errorf("invalid scope or limit accepted")
					}
				}
				return provider.Turn{Text: "Boundaries retained."}, nil
			}}
			engine := budgetEngine(t, adapter)
			input := request(t)
			input.MemoryScope = scope
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatal(final)
			}
		})
	}
}
