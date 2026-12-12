package core_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRunJournalsStreamedThinkingToolCallsAndCommandOutput(t *testing.T) {
	input := request(t)
	input.AllowExec = true
	calls := 0
	arguments := `{"argv":["/bin/sh","-c","printf hi"]}`
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		calls++
		if calls > 1 {
			return provider.Turn{Text: "done"}, nil
		}
		for _, progress := range []provider.Progress{
			{Kind: provider.ProgressThinking, Text: "Weigh "},
			{Kind: provider.ProgressThinking, Text: "options"},
			{Kind: provider.ProgressToolCall, CallID: "c", Name: "run_command"},
			{Kind: provider.ProgressToolCall, CallID: "c", Text: `{"argv":["/bin/sh","-c",`},
			{Kind: provider.ProgressToolCall, CallID: "c", Text: `"printf hi"]}`},
			{Kind: provider.ProgressToolCallDone, CallID: "c"},
		} {
			if err := provider.ReportProgress(ctx, progress); err != nil {
				return provider.Turn{}, err
			}
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "c", Name: "run_command", Arguments: json.RawMessage(arguments)}}}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{}, CommandOutputInterval: -1,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run ended %s", final.State)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	var thinking string
	var previews []core.ToolPreview
	var output *core.CommandOutput
	for _, event := range events {
		switch event.Kind {
		case "thinking_delta":
			thinking += event.Text
		case "tool_call_preview":
			previews = append(previews, *event.ToolPreview)
		case "command_output":
			output = event.CommandOutput
		case "tool_started":
		default:
			continue
		}
		if !slices.Contains(order, event.Kind) {
			order = append(order, event.Kind)
		}
	}
	if thinking != "Weigh options" {
		t.Fatalf("thinking %q", thinking)
	}
	if len(previews) < 2 || previews[0].CallID != "c" || previews[0].Name != "run_command" ||
		string(previews[0].Arguments) != `{}` || previews[0].Complete {
		t.Fatalf("first preview %+v", previews)
	}
	if last := previews[len(previews)-1]; !last.Complete || string(last.Arguments) != arguments || last.Bytes != len(arguments) {
		t.Fatalf("last preview %+v", last)
	}
	if output == nil || output.ToolCallID != "c" || output.Tail != "hi" || output.Bytes != 2 {
		t.Fatalf("command output %+v", output)
	}
	if !slices.Equal(order, []string{"thinking_delta", "tool_call_preview", "tool_started", "command_output"}) {
		t.Fatalf("event order %v", order)
	}
}
