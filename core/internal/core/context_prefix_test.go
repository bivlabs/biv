package core_test

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPrefixChangeCompactsUnderOriginalInstructionsBeforeUsingNewGrants(t *testing.T) {
	var old provider.Input
	var calls, compactions atomic.Int32
	adapter := compactBackend{
		backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			if calls.Add(1) == 1 {
				old = in
			} else if in.System == old.System || len(in.Tools) <= len(old.Tools) {
				return provider.Turn{}, errors.New("new instructions or permissions were not applied")
			}
			return provider.Turn{Text: "done"}, nil
		}},
		compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
			compactions.Add(1)
			if in.System != old.System || !reflect.DeepEqual(in.Tools, old.Tools) ||
				len(in.Messages) != 2 || in.Messages[0].Content != "old-task" {
				return provider.Compacted{}, errors.New("summary used a changed prefix or consumed the new task")
			}
			return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Content: "summary"}}}, nil
		},
	}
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
	input := request(t)
	input.Prompt = "old-task"
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	input.RequestID, input.SessionID, input.Prompt = "changed-prefix", first.SessionID, "new-task"
	input.Instructions, input.AllowWrite, input.Compact = "new-client-instructions", true, true
	second, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, second.ID); final.State != core.Completed || compactions.Load() != 1 {
		t.Fatalf("prefix change failed: %+v", final)
	}
	input.RequestID, input.Instructions, input.Compact = "uncompacted-prefix-change", "another-prefix", false
	third, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, third.ID); final.State != core.Failed || calls.Load() != 2 {
		t.Fatalf("changed compacted prefix silently reached the model: %+v", final)
	}
}

func TestUnknownTokenUsageDoesNotTriggerTokenCompaction(t *testing.T) {
	adapter := compactBackend{
		backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			return provider.Turn{Text: "done", Usage: provider.Usage{Known: true, InputTokens: 99999}}, nil
		}},
		compact: func(context.Context, provider.Input) (provider.Compacted, error) {
			return provider.Compacted{}, errors.New("unknown counts triggered compaction")
		},
	}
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
	input := request(t)
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	input.RequestID, input.SessionID, input.CompactAtTokens = "unknown-counts", first.SessionID, 1
	second, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, second.ID); final.State != core.Completed {
		t.Fatalf("unknown usage was treated as a measured budget: %+v", final)
	}
}
