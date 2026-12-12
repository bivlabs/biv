package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func largeText(n int) string {
	var text strings.Builder
	for i := 0; text.Len() < n; i++ {
		fmt.Fprintf(&text, "%07d line of a large tool result\n", i)
	}
	return text.String()[:n]
}

func readsOf(t *testing.T, workspace string, sizes ...int) ([]provider.ToolCall, map[string]string) {
	t.Helper()
	var calls []provider.ToolCall
	contents := map[string]string{}
	for i, size := range sizes {
		id, name := fmt.Sprintf("read-%d", i), fmt.Sprintf("file%d.txt", i)
		contents[id] = largeText(size)
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(contents[id]), 0o600); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, provider.ToolCall{ID: id, Name: "read_file", Arguments: json.RawMessage(`{"path":"` + name + `"}`)})
	}
	return calls, contents
}

func toolResults(messages []provider.Message) map[string]string {
	results := map[string]string{}
	for _, message := range messages {
		if message.Role == provider.ToolRole {
			results[message.ToolCallID] = message.Content
		}
	}
	return results
}

func folded(t *testing.T, content, original string) int {
	t.Helper()
	head, notice, ok := strings.Cut(content, "\n\nNote: this read_file result is ")
	if !ok || !strings.HasPrefix(original, head) || !strings.HasSuffix(head, "\n") ||
		!strings.HasPrefix(notice, fmt.Sprintf("%d bytes; the first %d are shown above and %d are not shown.", len(original), len(head), len(original)-len(head))) ||
		!strings.Contains(notice, "read_file with offset_bytes and limit_bytes") || !strings.HasSuffix(notice, "instead of repeating the same call.") {
		t.Fatalf("not a folded result: %.200q ... %.300q", head, notice)
	}
	return len(head)
}

func foldDecisions(t *testing.T, engine *core.Engine, id core.RunID) []core.FoldedToolResult {
	t.Helper()
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var decisions []core.FoldedToolResult
	for _, event := range events {
		if event.Kind == "tool_results_folded" && event.ToolFold != nil {
			decisions = append(decisions, event.ToolFold.Results...)
		}
	}
	return decisions
}

func journaledResults(t *testing.T, engine *core.Engine, id core.RunID) map[string]string {
	t.Helper()
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var messages []provider.Message
	for _, event := range events {
		if event.Kind == "message" && event.Message != nil {
			messages = append(messages, *event.Message)
		}
	}
	return toolResults(messages)
}

func TestToolResultsOverTheByteCeilingFoldAndTheRunContinues(t *testing.T) {
	input := request(t)
	calls, contents := readsOf(t, input.Workspace, 1_000_000, 1_000_000, 1_000_000, 1_000_000, 1_000_000)
	seen := make(chan []provider.Message, 4)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- append([]provider.Message(nil), in.Messages...)
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("five 1 MB results stopped the run: %s %s", final.State, final.Error)
	}
	<-seen
	sent := toolResults(<-seen)
	decisions := foldDecisions(t, engine, run.ID)
	if len(sent) != 5 || len(decisions) != 5 {
		t.Fatalf("%d results sent, %d fold decisions", len(sent), len(decisions))
	}
	for _, decision := range decisions {
		kept := folded(t, sent[decision.ToolCallID], contents[decision.ToolCallID])
		if decision.Tool != "read_file" || decision.OriginalBytes != 1_000_000 || decision.KeptBytes != kept ||
			len(sent[decision.ToolCallID]) > 16<<10 {
			t.Fatalf("decision %+v for a %d-byte folded result", decision, len(sent[decision.ToolCallID]))
		}
	}
	for id, content := range journaledResults(t, engine, run.ID) {
		if content != contents[id] {
			t.Fatalf("the journal changed result %s", id)
		}
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if engine, err = newTestEngine(t, t.Context(), config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	next := input
	next.RequestID, next.SessionID, next.Prompt = "after-restart", run.SessionID, "and now?"
	later, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, later.ID); final.State != core.Completed {
		t.Fatalf("the run after the restart stopped: %s %s", final.State, final.Error)
	}
	rebuilt := toolResults(<-seen)
	for id, content := range sent {
		if rebuilt[id] != content {
			t.Fatalf("the rebuilt conversation changed result %s: %d bytes instead of %d", id, len(rebuilt[id]), len(content))
		}
	}
}

func oneSizeFolds(t *testing.T, input core.Request, sizes []int, whole, share, turn int,
	start func([]provider.ToolCall) (*core.Engine, func() map[string]string)) {
	t.Helper()
	calls, contents := readsOf(t, input.Workspace, sizes...)
	engine, sent := start(calls)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the turn's results stopped the run: %s %s", final.State, final.Error)
	}
	decided := map[string]bool{}
	for _, decision := range foldDecisions(t, engine, run.ID) {
		decided[decision.ToolCallID] = true
	}
	results, total := sent(), 0
	for i, call := range calls {
		content := results[call.ID]
		total += len(content)
		if sizes[i] == whole {
			if content != contents[call.ID] || decided[call.ID] {
				t.Fatalf("result %s fits but changed", call.ID)
			}
			continue
		}
		folded(t, content, contents[call.ID])
		if !decided[call.ID] || len(content) > share || len(content) < share-1024 {
			t.Fatalf("result %s reached the model as %d bytes, not folded to the common %d", call.ID, len(content), share)
		}
	}
	if total > turn {
		t.Fatalf("the turn's results are %d bytes, over its %d", total, turn)
	}
}

func TestToolResultsOverTheTurnShareFoldTheLargestToOneSize(t *testing.T) {
	sizes := []int{500 << 10, 40 << 10, 500 << 10, 500 << 10, 40 << 10, 500 << 10, 500 << 10, 40 << 10, 500 << 10, 500 << 10}
	oneSizeFolds(t, request(t), sizes, 40<<10, (2<<20-3*(40<<10))/7, 2<<20, func(calls []provider.ToolCall) (*core.Engine, func() map[string]string) {
		seen := make(chan []provider.Message, 2)
		engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			seen <- append([]provider.Message(nil), in.Messages...)
			if len(in.Messages) == 1 {
				return provider.Turn{ToolCalls: calls}, nil
			}
			return provider.Turn{Text: "done"}, nil
		}})
		return engine, func() map[string]string {
			<-seen
			return toolResults(<-seen)
		}
	})
}

func TestAKnownWindowFoldsResultsUnderTheirShareToOneSize(t *testing.T) {
	sizes := []int{60_000, 60_000, 10_000, 60_000, 60_000, 60_000, 10_000, 60_000, 60_000, 60_000}
	input := request(t)
	input.MaxTokens = 0
	oneSizeFolds(t, input, sizes, 10_000, (252_000-2*10_000)/8, 252_000, func(calls []provider.ToolCall) (*core.Engine, func() map[string]string) {
		window, output := int64(200_000), int64(32_000)
		seen := make(chan []provider.Message, 2)
		engine := budgetEngine(t, describedBackend{info: provider.ModelInfo{Model: input.Model, RequestedModel: input.Model,
			Native: []byte(`{"unknown":true}`), ContextWindowTokens: &window, MaxContextWindowTokens: &window, MaxOutputTokens: &output},
			compactBackend: compactBackend{backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				seen <- append([]provider.Message(nil), in.Messages...)
				if len(in.Messages) == 1 {
					return provider.Turn{ToolCalls: calls}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}}, compact: func(context.Context, provider.Input) (provider.Compacted, error) {
				return provider.Compacted{}, provider.ErrCompaction
			}}})
		return engine, func() map[string]string {
			<-seen
			return toolResults(<-seen)
		}
	})
}

func TestAKnownWindowFoldsEachResultToItsTokenShare(t *testing.T) {
	for _, test := range []struct {
		name         string
		window       int64
		maxTokens    int
		contextBytes int
		largest      int
		source       string
	}{
		{"window", 100_000, 0, 0, 12_500 * 3, "model_info"},
		{"window under an explicit output limit", 100_000, 4_000, 0, 12_000 * 3, "lookup"},
		{"byte ceiling under a large window", 10_000_000, 0, 300_000, 300_000 / 8, "model_info"},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.MaxTokens, input.ContextBytes = test.maxTokens, test.contextBytes
			calls, contents := readsOf(t, input.Workspace, 200_000, 120_000, 40)
			var mu sync.Mutex
			var sent map[string]string
			engine, _, _ := automaticEngine(t, input, test.window, func(n int32, in provider.Input) (provider.Turn, error) {
				if n == 1 {
					return provider.Turn{ToolCalls: calls}, nil
				}
				mu.Lock()
				sent = toolResults(in.Messages)
				mu.Unlock()
				return provider.Turn{Text: "done"}, nil
			})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("the run stopped: %s %s", final.State, final.Error)
			}
			if window := modelWindowOf(t, engine, run.ID); window == nil || *window != (core.ModelWindow{Tokens: test.window, Source: test.source}) {
				t.Fatalf("the run folded by %+v, want %d tokens from %s", window, test.window, test.source)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, call := range calls[:2] {
				if kept := folded(t, sent[call.ID], contents[call.ID]); len(sent[call.ID]) > test.largest || kept <= 16<<10 {
					t.Fatalf("%s kept %d bytes in a %d-byte result; the share is %d bytes", call.ID, kept, len(sent[call.ID]), test.largest)
				}
			}
			if sent[calls[2].ID] != contents[calls[2].ID] {
				t.Fatal("a small result changed")
			}
		})
	}
}

func TestARebuildWithoutProviderStateKeepsTheFold(t *testing.T) {
	input := request(t)
	input.MaxTurns = 3
	calls, contents := readsOf(t, input.Workspace, 1_000_000, 1_000_000, 1_000_000, 1_000_000, 1_000_000)
	seen := make(chan []provider.Message, 4)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- append([]provider.Message(nil), in.Messages...)
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: calls, Native: &provider.NativeState{Provider: provider.OpenAI,
				Blocks: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"turn-1"}`)}}}, nil
		}
		if carriesState(in) {
			return provider.Turn{}, &provider.HTTPError{Status: 400, Code: "invalid_encrypted_content"}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the rebuilt turn stopped: %s %s", final.State, final.Error)
	}
	<-seen
	refused, resent := toolResults(<-seen), toolResults(<-seen)
	for _, call := range calls {
		folded(t, resent[call.ID], contents[call.ID])
		if resent[call.ID] != refused[call.ID] {
			t.Fatalf("the rebuild changed result %s", call.ID)
		}
	}
}

func TestASessionMovedToAnotherRouteKeepsTheFold(t *testing.T) {
	input := request(t)
	calls, contents := readsOf(t, input.Workspace, 1_000_000, 1_000_000, 1_000_000, 1_000_000, 1_000_000)
	seen := make(chan []provider.Message, 4)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- append([]provider.Message(nil), in.Messages...)
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the first route stopped: %s %s", final.State, final.Error)
	}
	<-seen
	sent := toolResults(<-seen)
	next := input
	next.RequestID, next.SessionID, next.Prompt, next.Model, next.AllowRouteChange = "moved", run.SessionID, "and now?", "moved", true
	later, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, later.ID); final.State != core.Completed {
		t.Fatalf("the moved session stopped: %s %s", final.State, final.Error)
	}
	moved := toolResults(<-seen)
	for _, call := range calls {
		folded(t, moved[call.ID], contents[call.ID])
		if moved[call.ID] != sent[call.ID] {
			t.Fatalf("the move changed result %s", call.ID)
		}
	}
}

func TestARebuildWithoutProviderStateKeepsAnEarlierRunsFold(t *testing.T) {
	input := request(t)
	input.MaxTurns = 3
	calls, contents := readsOf(t, input.Workspace, 1_000_000, 1_000_000, 1_000_000, 1_000_000, 1_000_000)
	if err := os.WriteFile(filepath.Join(input.Workspace, "small.txt"), []byte("small\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	small := provider.ToolCall{ID: "read-small", Name: "read_file", Arguments: json.RawMessage(`{"path":"small.txt"}`)}
	native := &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"again"}`)}}
	seen := make(chan []provider.Message, 8)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- append([]provider.Message(nil), in.Messages...)
		last := in.Messages[len(in.Messages)-1]
		switch {
		case len(in.Messages) == 1:
			return provider.Turn{ToolCalls: calls}, nil
		case last.Role == provider.User && last.Content == "again":
			return provider.Turn{ToolCalls: []provider.ToolCall{small}, Native: native}, nil
		case carriesState(in):
			return provider.Turn{}, &provider.HTTPError{Status: 400, Code: "invalid_encrypted_content"}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the first run stopped: %s %s", final.State, final.Error)
	}
	<-seen
	sent := toolResults(<-seen)
	next := input
	next.RequestID, next.SessionID, next.Prompt = "again", run.SessionID, "again"
	later, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, later.ID); final.State != core.Completed {
		t.Fatalf("the rebuilt run stopped: %s %s", final.State, final.Error)
	}
	<-seen
	<-seen
	resent := toolResults(<-seen)
	for _, call := range calls {
		folded(t, resent[call.ID], contents[call.ID])
		if resent[call.ID] != sent[call.ID] {
			t.Fatalf("the rebuild changed the earlier run's result %s", call.ID)
		}
	}
}
