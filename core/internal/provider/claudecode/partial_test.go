package claudecode_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPartialMessagesStreamTextThinkingAndToolInputOnce(t *testing.T) {
	c, _, _ := client(t, "partial")
	input := provider.Input{RunID: "run-1", Model: "sonnet", Messages: []provider.Message{{Role: provider.User, Content: "hi"}},
		Tools: []provider.Tool{{Name: "echo", Description: "Returns its text.", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	var shown []string
	var progress []provider.Progress
	emit := func(text string) error { shown = append(shown, text); return nil }
	ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error {
		progress = append(progress, p)
		return nil
	})
	first, err := c.Complete(ctx, input, emit)
	if err != nil || first.Text != "Checking." || len(first.ToolCalls) != 1 || first.ToolCalls[0].ID != "toolu_1" {
		t.Fatalf("the first step was %+v: %v", first, err)
	}
	input.Messages = append(input.Messages,
		provider.Message{Role: provider.Assistant, Content: first.Text, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "toolu_1", Content: "pong"})
	second, err := c.Complete(ctx, input, emit)
	if err != nil || second.Text != "Got pong" || !slices.Equal(shown, []string{"Check", "ing.", "Got pong"}) {
		t.Fatalf("the answer was %+v after showing %q: %v", second, shown, err)
	}
	want := []provider.Progress{
		{Kind: provider.ProgressThinking, Text: "Look first"},
		{Kind: provider.ProgressToolCall, CallID: "toolu_1", Name: "echo"},
		{Kind: provider.ProgressToolCall, CallID: "toolu_1", Text: `{"text":`},
		{Kind: provider.ProgressToolCall, CallID: "toolu_1", Text: `"ping"}`},
		{Kind: provider.ProgressToolCallDone, CallID: "toolu_1"},
	}
	if !reflect.DeepEqual(progress, want) {
		t.Fatalf("progress %+v", progress)
	}
}
