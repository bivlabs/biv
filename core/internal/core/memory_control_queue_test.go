package core_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryControlRechecksQueuedExtractionAndRecallAtModelAdmission(t *testing.T) {
	for _, extraction := range []bool{false, true} {
		t.Run(map[bool]string{false: "recall", true: "extraction"}[extraction], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var extracted atomic.Int32
			var finalInput provider.Input
			engine := budgetEngine(t, backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
				last := input.Messages[len(input.Messages)-1]
				if last.Content == "occupy-slot" {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
				}
				if input.RunID != "" && last.Content == "extract" {
					extracted.Add(1)
				}
				if last.Content == "opaque user words: Decision-point memory" {
					finalInput = input
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "queued-search", Name: "memory_search",
						Arguments: []byte(`{"scope":"workspace","query":"fixture"}`)}}}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}}, core.ModelConcurrency{Total: 1})
			base := request(t)
			base.MemoryScope = "workspace"
			if _, err := engine.UpdateMemory(ctx, memory.Change{Key: memory.Key{Scope: "workspace",
				Workspace: base.Workspace, ID: "sample"}, RequestID: "seed-note", Content: "private-memory-marker"}); err != nil {
				t.Fatal(err)
			}
			seed, err := engine.Submit(ctx, base)
			if err != nil {
				t.Fatal(err)
			}
			completed(t, engine, seed.ID)
			source := runEvent(t, engine, seed.ID, func(e core.Event) bool {
				return e.Message != nil && e.Message.Role == provider.User
			})
			blocker := base
			blocker.RequestID, blocker.Prompt = "blocker", "occupy-slot"
			blocked, err := engine.Submit(ctx, blocker)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			input := base
			input.RequestID, input.SessionID, input.Prompt = "candidate", seed.SessionID, "opaque user words: Decision-point memory"
			input.Instructions = "Keep these opaque instructions exactly."
			input.MemoryGate = &core.RunMemoryGate{Point: "plan_agreement"}
			if extraction {
				input.SessionID, input.Prompt, input.MemoryScope, input.MemoryGate = "", "extract", "", nil
				input.Mode, input.MaxTurns = "plan", 1
				input.MemoryExtraction = &core.MemoryExtraction{SessionID: seed.SessionID,
					Sources: []core.MemoryEventReference{{RunID: seed.ID, Sequence: source.Sequence}}}
			}
			waiting, err := engine.Submit(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if err := modelWaitEvent(ctx, engine, waiting.ID); err != nil {
				t.Fatal(err)
			}
			setMemoryMode(t, engine, seed, memory.MemoryOff)
			close(release)
			completed(t, engine, blocked.ID)
			final := completed(t, engine, waiting.ID)
			if extraction {
				if final.State != core.Failed || extracted.Load() != 0 {
					t.Fatalf("queued extraction escaped: %s calls=%d %s", final.State, extracted.Load(), final.Error)
				}
			} else {
				if final.State != core.Completed || strings.Contains(finalInput.System, "private-memory-marker") ||
					!strings.Contains(finalInput.System, input.Instructions) {
					t.Fatalf("off changed work or leaked recall: %s %s\n%s", final.State, final.Error, finalInput.System)
				}
				for _, message := range finalInput.Messages {
					if message.MemoryReference {
						t.Fatal("queued memory gate reached the model")
					}
				}
				gate := runEvent(t, engine, waiting.ID, func(e core.Event) bool { return e.Kind == "memory_gate" })
				if gate.Gate == nil || gate.Gate.Suppressed != "memory_off" || gate.Message != nil {
					t.Fatalf("missing typed suppression receipt: %+v", gate)
				}
				result := runEvent(t, engine, waiting.ID, func(e core.Event) bool { return e.Message != nil && e.Message.ToolCallID == "queued-search" })
				if !result.Message.IsError || result.Message.Content != "\nTool error: invalid tool arguments: tool \"memory_search\" is not available in this turn" {
					t.Fatalf("admission used the offer prepared before queuing: %+v", result.Message)
				}
			}
		})
	}
}
