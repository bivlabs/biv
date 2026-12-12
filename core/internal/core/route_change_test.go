package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func routeConfig(t *testing.T, inputs chan<- []provider.Message, refuse ...func(provider.Input) bool) core.Config {
	t.Helper()
	var calls atomic.Int32
	adapter := compactBackend{
		backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			inputs <- append([]provider.Message(nil), in.Messages...)
			for _, refused := range refuse {
				if refused(in) {
					return provider.Turn{}, &provider.HTTPError{Status: 400, Code: "invalid_encrypted_content"}
				}
			}
			answer := provider.Turn{Text: fmt.Sprintf("answer-%d", calls.Add(1))}
			if in.Messages[len(in.Messages)-1].Content != "quiet" {
				block := fmt.Sprintf(`{"type":"reasoning","encrypted_content":"%s"}`, in.Model)
				answer.Native = &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(block)}}
			}
			return answer, nil
		}},
		compact: func(context.Context, provider.Input) (provider.Compacted, error) {
			return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Native: &provider.NativeState{
				Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{"type":"compaction","encrypted_content":"summary"}`)}}}}}, nil
		},
	}
	return core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
}

func turn(t *testing.T, engine *core.Engine, request core.Request, inputs <-chan []provider.Message) (core.Run, string) {
	t.Helper()
	run, err := engine.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Completed {
		t.Fatalf("run %s failed: %v", request.RequestID, final.Error)
	}
	return final, described(<-inputs)
}

func described(messages []provider.Message) string {
	var parts []string
	for _, message := range messages {
		if strings.HasPrefix(message.Content, "\n\nCanonical input sources") {
			continue
		}
		part := string(message.Role) + ":" + message.Content
		if message.Native != nil {
			part += "+native"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " | ")
}

func TestSessionContinuesOnAnotherRouteOnlyWhenAllowed(t *testing.T) {
	inputs := make(chan []provider.Message, 8)
	config := routeConfig(t, inputs)
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	next := request(t)
	next.Prompt = "one"
	first, _ := turn(t, engine, next, inputs)
	next.RequestID, next.SessionID, next.Prompt, next.Compact = "two", first.SessionID, "two", true
	if _, seen := turn(t, engine, next, inputs); seen != "assistant:+native | user:two" {
		t.Fatalf("the fixture did not compact natively: %s", seen)
	}

	next.RequestID, next.Prompt, next.Compact, next.Model = "three", "three", false, "other"
	if _, err := engine.Submit(t.Context(), next); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("a session changed its model without being asked: %v", err)
	}
	next.AllowRouteChange = true
	third, seen := turn(t, engine, next, inputs)
	if third.SessionID != first.SessionID || third.SessionIndex != 3 ||
		seen != "user:one | assistant:answer-1 | user:two | assistant:answer-2 | user:three" {
		t.Fatalf("the other route did not receive the original conversation: %s", seen)
	}

	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if engine, err = newTestEngine(t, t.Context(), config); err != nil {
		t.Fatal(err)
	}
	_, events, _, err := engine.Snapshot(third.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var change *core.RouteChange
	for _, event := range events {
		if event.Kind == "context_route_changed" {
			change = event.RouteChange
		}
	}
	if change == nil || change.From.Model != "fixture" || change.To.Model != "other" ||
		change.AccountChanged || change.DroppedProviderState != 2 {
		t.Fatalf("the route change was not recorded durably: %+v", change)
	}
	next.RequestID, next.Prompt, next.AllowRouteChange = "four", "four", false
	if _, seen := turn(t, engine, next, inputs); seen != "user:one | assistant:answer-1 | user:two | "+
		"assistant:answer-2 | user:three | assistant:answer-3+native | user:four" {
		t.Fatalf("a restart changed the recorded context or the new route lost its own state: %s", seen)
	}

	next.RequestID, next.Prompt, next.AllowRouteChange, next.Model = "five", "five", true, "fixture"
	fifth, seen := turn(t, engine, next, inputs)
	if seen != "user:one | assistant:answer-1+native | user:two | assistant:answer-2+native | user:three | "+
		"assistant:answer-3 | user:four | assistant:answer-4 | user:five" {
		t.Fatalf("returning to the first route did not bring back only its own state: %s", seen)
	}
	if _, events, _, err = engine.Snapshot(fifth.ID, 0); err != nil {
		t.Fatal(err)
	}
	change = nil
	for _, event := range events {
		if event.Kind == "context_route_changed" {
			change = event.RouteChange
		}
	}
	if change == nil || change.From.Model != "other" || change.To.Model != "fixture" ||
		change.DroppedProviderState != 2 || change.RestoredProviderState != 2 {
		t.Fatalf("the return was not recorded: %+v", change)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if engine, err = newTestEngine(t, t.Context(), config); err != nil {
		t.Fatal(err)
	}
	next.RequestID, next.Prompt, next.AllowRouteChange = "six", "six", false
	if _, seen := turn(t, engine, next, inputs); seen != "user:one | assistant:answer-1+native | user:two | "+
		"assistant:answer-2+native | user:three | assistant:answer-3 | user:four | assistant:answer-4 | user:five | "+
		"assistant:answer-5+native | user:six" {
		t.Fatalf("a restart changed the restored context: %s", seen)
	}
}

func TestStateBroughtBackForARouteIsLeftOutOnTheNextRoute(t *testing.T) {
	inputs := make(chan []provider.Message, 4)
	engine, err := newTestEngine(t, t.Context(), routeConfig(t, inputs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	next := request(t)
	next.Prompt = "one"
	first, _ := turn(t, engine, next, inputs)
	next.RequestID, next.SessionID, next.Prompt, next.Model, next.AllowRouteChange = "two", first.SessionID, "two", "other", true
	turn(t, engine, next, inputs)
	next.RequestID, next.Prompt, next.Model = "three", "quiet", "fixture"
	if _, seen := turn(t, engine, next, inputs); seen != "user:one | assistant:answer-1+native | user:two | "+
		"assistant:answer-2 | user:quiet" {
		t.Fatalf("the first route did not get its own state back: %s", seen)
	}
	next.RequestID, next.Prompt, next.Model = "four", "four", "third"
	if _, seen := turn(t, engine, next, inputs); seen != "user:one | assistant:answer-1 | user:two | "+
		"assistant:answer-2 | user:quiet | assistant:answer-3 | user:four" {
		t.Fatalf("state brought back for one route reached another: %s", seen)
	}
}

func TestForkMovesToAnotherRouteOnlyWhenAllowed(t *testing.T) {
	inputs := make(chan []provider.Message, 4)
	engine, err := newTestEngine(t, t.Context(), routeConfig(t, inputs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	source := request(t)
	source.Prompt = "one"
	first, _ := turn(t, engine, source, inputs)
	fork := source
	fork.RequestID, fork.Prompt, fork.Model = "fork", "branch", "other"
	fork.Fork = &core.ForkReference{RunID: first.ID, Sequence: first.Sequence}
	if _, err := engine.Submit(t.Context(), fork); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("a fork changed its model without being asked: %v", err)
	}
	fork.AllowRouteChange = true
	branch, seen := turn(t, engine, fork, inputs)
	if branch.SessionID == first.SessionID || seen != "user:one | assistant:answer-1 | user:branch" {
		t.Fatalf("the fork did not receive the source conversation: %s", seen)
	}
}
