package core_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type windowBackend struct {
	compactBackend
	windows map[string]int64
}

func (b windowBackend) DescribeModel(_ context.Context, model string, _ provider.Credential) (provider.ModelInfo, error) {
	window := b.windows[model]
	return provider.ModelInfo{Model: model, RequestedModel: model, Native: []byte(`{"unknown":true}`),
		ContextWindowTokens: &window, MaxContextWindowTokens: &window}, nil
}

type movedSession struct {
	prompts     []string
	compactions int32
	seen        string
	trigger     string
	checkpoint  string
	largest     int64
}

func moveSession(t *testing.T, window int64, history string) movedSession {
	t.Helper()
	var mu sync.Mutex
	var prompts []string
	var largest int64
	var compactions atomic.Int32
	measure := func(in provider.Input) {
		if in.Model == "moved" {
			mu.Lock()
			largest = max(largest, windowTokens(in))
			mu.Unlock()
		}
	}
	inputs := make(chan []provider.Message, 8)
	adapter := windowBackend{windows: map[string]int64{"fixture": 1_000_000, "moved": window},
		compactBackend: compactBackend{
			backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				measure(in)
				if strings.HasPrefix(in.System, "You are handing a working session over") {
					mu.Lock()
					defer mu.Unlock()
					prompts = append(prompts, in.Messages[0].Content)
					return provider.Turn{Text: fmt.Sprintf("summary %d", len(prompts))}, nil
				}
				inputs <- append([]provider.Message(nil), in.Messages...)
				return provider.Turn{Text: "answer"}, nil
			}},
			compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
				measure(in)
				compactions.Add(1)
				return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "native"}}}, nil
			}}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	next := request(t)
	next.MaxTokens = 0
	for i, word := range []string{"one", "two", "three"} {
		next.RequestID, next.Prompt = fmt.Sprintf("r%d", i), word+"\n"+history
		run, _ := turn(t, engine, next, inputs)
		next.SessionID = run.SessionID
	}
	next.RequestID, next.Prompt, next.Model, next.AllowRouteChange = "moved", "four", "moved", true
	moved, seen := turn(t, engine, next, inputs)
	_, events, _, err := engine.Snapshot(moved.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	result := movedSession{compactions: compactions.Load(), seen: seen}
	for _, event := range events {
		if event.Context != nil && event.Context.Decision == "compact" {
			result.trigger = event.Context.Reason
		}
		if event.Kind == "context_compacted" && event.Checkpoint != nil {
			result.checkpoint = event.Checkpoint.Reason
		}
	}
	mu.Lock()
	defer mu.Unlock()
	result.prompts = append(result.prompts, prompts...)
	result.largest = largest
	return result
}

func TestAMovedSessionTooLargeForTheNewModelIsSummarizedByIt(t *testing.T) {
	moved := moveSession(t, 40_000, strings.Repeat("a line of earlier work\n", 2300))
	if len(moved.prompts) != 2 || !strings.Contains(moved.prompts[0], "Conversation part 1 of 2") ||
		!strings.HasPrefix(moved.prompts[1], "Summary of the parts before this one:\nsummary 1") || moved.compactions != 0 {
		t.Fatalf("the new model did not summarize the history part by part: %d native, %q", moved.compactions, moved.prompts)
	}
	if !strings.HasPrefix(moved.seen, "user:"+core.HandoffSummaryHeader+"summary 2 | assistant:answer | user:three") ||
		!strings.HasSuffix(moved.seen, "assistant:answer | user:four") {
		t.Fatalf("the moved session did not continue from the summary and the kept tail: %.200s", moved.seen)
	}
	if moved.trigger != "route_window" || moved.checkpoint != "handoff_summary" {
		t.Fatalf("the summary was not recorded: trigger %q, checkpoint %q", moved.trigger, moved.checkpoint)
	}
}

func TestAMovedSessionThatFitsTheNewModelIsSentWhole(t *testing.T) {
	moved := moveSession(t, 400_000, strings.Repeat("a line of earlier work\n", 2300))
	if len(moved.prompts) != 0 || moved.compactions != 0 || moved.trigger != "" ||
		!strings.HasPrefix(moved.seen, "user:one\n") || !strings.HasSuffix(moved.seen, "assistant:answer | user:four") {
		t.Fatalf("a history that fits was summarized or cut: %d summaries, %d native, trigger %q", len(moved.prompts), moved.compactions, moved.trigger)
	}
}
