package core_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestTheAccidentGuardRefusesAModelCommandAndTheRunContinues(t *testing.T) {
	for _, target := range []string{"credentials", filepath.Join("control", "operator.root"), filepath.Join("ext", "mcp.json")} {
		t.Run(target, func(t *testing.T) {
			directory := t.TempDir()
			arguments, err := json.Marshal(map[string]any{"argv": []string{"/bin/ls", filepath.Join(directory, target)}})
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			result := make(chan provider.Message, 1)
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "guarded", Name: "run_command", Arguments: arguments}}}, nil
				}
				for _, message := range in.Messages {
					if message.ToolCallID == "guarded" {
						result <- message
					}
				}
				return provider.Turn{Text: "done"}, nil
			}}
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input := request(t)
			input.AllowExec = true
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("the run stopped at the refusal: %s %s", final.State, final.Error)
			}
			want := "Tool error: blocked command: engine credentials. This needs the owner; do not try another way."
			if message := <-result; !message.IsError || !strings.HasSuffix(message.Content, want) {
				t.Fatalf("the model was told %+v", message)
			}
			recorded := runEvent(t, engine, run.ID, func(e core.Event) bool {
				return e.Kind == "message" && e.Message != nil && e.Message.ToolCallID == "guarded"
			})
			if !recorded.Message.IsError || !strings.HasSuffix(recorded.Message.Content, want) {
				t.Fatalf("the journal recorded %+v", recorded.Message)
			}
		})
	}
}
