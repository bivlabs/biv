package anthropic_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAHostedCallOfAnotherRouteReachesTheMessagesAPIAsText(t *testing.T) {
	in := input(provider.APIKey)
	in.Messages = append(in.Messages,
		provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{
			{ID: "ws_1", Name: "web_search", Arguments: json.RawMessage(`{"query":"go release"}`), Hosted: true}}},
		provider.Message{Role: provider.ToolRole, ToolCallID: "ws_1", Content: "Go 1.30 shipped in August."},
		provider.Message{Role: provider.Assistant, Content: "It shipped in August."},
		provider.Message{Role: provider.User, Content: "Thanks."})
	bodies := make(chan string, 1)
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodies <- string(data)
		events(t, w, start, textStart, textDelta, blockStop, end, stop)
	})
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	body := <-bodies
	if strings.Contains(body, "tool_use") || strings.Contains(body, "tool_result") ||
		!strings.Contains(body, `[hosted web_search {\"query\":\"go release\"}]\nGo 1.30 shipped in August.`) {
		t.Fatalf("a hosted call reached the Messages API as %s", body)
	}
}
