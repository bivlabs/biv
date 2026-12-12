package core

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestInputProjectionCannotBecomeOriginalConversationOrMemory(t *testing.T) {
	f := inputJournals(t)
	past := f.run(Run{ID: "past", State: Completed, CreatedAt: time.Now().Add(-time.Minute),
		Request: Request{Prompt: "The original instruction."}})
	original := f.prompt(past)
	projection := f.event(past.run.ID, Event{Kind: "input_sources",
		Message: &provider.Message{Role: provider.User, Content: "projection-only-needle"}})
	reader := f.run(Run{ID: "reader", CreatedAt: time.Now().Add(time.Second), Request: Request{MemoryScope: "workspace"}})
	search, err := reader.conversationTool(t.Context(), provider.ToolCall{Name: "conversation_search",
		Arguments: json.RawMessage(`{"query":"projection-only-needle"}`)})
	var matches ConversationSearch
	if err != nil || json.Unmarshal([]byte(search), &matches) != nil || len(matches.Matches) != 0 {
		t.Fatalf("engine projection appeared as a conversation: %s %v", search, err)
	}
	args, err := json.Marshal(map[string]any{"run_id": projection.RunID, "sequence": projection.Sequence})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := reader.conversationTool(t.Context(), provider.ToolCall{Name: "conversation_read", Arguments: args}); err == nil ||
		strings.Contains(data, "projection-only-needle") {
		t.Fatalf("projection was admitted as an original source: %s %v", data, err)
	}
	args, err = json.Marshal(map[string]any{"run_id": original.RunID, "sequence": original.Sequence, "after": 4})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := reader.conversationTool(t.Context(), provider.ToolCall{Name: "conversation_read", Arguments: args}); err != nil ||
		!strings.Contains(data, "The original instruction.") || strings.Contains(data, "projection-only-needle") {
		t.Fatalf("neighbor read lost original/projection distinction: %s %v", data, err)
	}
	f.mu.Lock()
	_, err = f.sourceFactsLocked(t.Context(), memory.Source{RunID: string(projection.RunID), Sequence: projection.Sequence})
	f.mu.Unlock()
	if !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("projection could become a memory source: %v", err)
	}
}
