package claudecode

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestUnseenStartsAfterTheLatestClaudeCodeSession(t *testing.T) {
	session := &provider.NativeState{Provider: provider.Anthropic,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"claude_code_session","session_id":"fixture"}`)}}
	messages := []provider.Message{
		{Role: provider.User, Content: "first"},
		{Role: provider.Assistant, Content: "answer", Native: session},
		{Role: provider.User, Content: "second"},
	}
	if unseen := (&Client{}).Unseen(messages); len(unseen) != 1 || unseen[0].Content != "second" {
		t.Fatalf("a resumed session was budgeted on %+v", unseen)
	}
	if unseen := (&Client{}).Unseen(messages[:1]); len(unseen) != 1 {
		t.Fatalf("without a session every message is unseen, got %+v", unseen)
	}
}
