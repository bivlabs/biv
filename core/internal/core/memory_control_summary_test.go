package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryReferencesAreNotFlattenedIntoSummarySources(t *testing.T) {
	messages := []provider.Message{
		{Role: provider.User, Content: "Decision-point memory with identical text.", MemoryReference: true},
		{Role: provider.User, Content: "Decision-point memory with identical text."},
		{Role: provider.Assistant, Content: "A real reply.", Native: &provider.NativeState{
			Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{"memory_reference":true}`)}}},
	}
	before, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	lines := renderForSummary(messages, 4096)
	if len(lines) != 2 {
		t.Fatalf("core references became summary sources: %v", lines)
	}
	var first, second handoffLine
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if first.Role != provider.User || first.Content != messages[1].Content ||
		second.Role != provider.Assistant || second.Content != messages[2].Content {
		t.Fatalf("ordinary conversation text was rewritten: %+v %+v", first, second)
	}
	after, err := json.Marshal(messages)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("summary projection changed the original source")
	}
}
