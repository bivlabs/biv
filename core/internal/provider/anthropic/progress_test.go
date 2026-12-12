package anthropic_test

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestStreamReportsThinkingAndToolCallsAsTheyArrive(t *testing.T) {
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		events(t, w, start,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Weigh "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"options"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c","name":"write_file","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a.go\","}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"content\":\"x\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`, stop)
	})
	var got []provider.Progress
	ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error {
		got = append(got, p)
		return nil
	})
	turn, err := client.Complete(ctx, input(provider.APIKey), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []provider.Progress{
		{Kind: provider.ProgressThinking, Text: "Weigh "},
		{Kind: provider.ProgressThinking, Text: "options"},
		{Kind: provider.ProgressToolCall, CallID: "c", Name: "write_file"},
		{Kind: provider.ProgressToolCall, CallID: "c", Text: `{"path":"a.go",`},
		{Kind: provider.ProgressToolCall, CallID: "c", Text: `"content":"x"}`},
		{Kind: provider.ProgressToolCallDone, CallID: "c"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("progress %+v", got)
	}
	if len(turn.ToolCalls) != 1 || string(turn.ToolCalls[0].Arguments) != `{"path":"a.go","content":"x"}` {
		t.Fatalf("tool calls %+v", turn.ToolCalls)
	}
}
