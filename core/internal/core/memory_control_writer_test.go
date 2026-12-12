package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryControlBlocksAWriteReturnedByAnAlreadyRunningModel(t *testing.T) {
	for _, mode := range []memory.ControlMode{memory.MemoryOff, memory.RecallOnly} {
		t.Run(string(mode), func(t *testing.T) {
			var engine *core.Engine
			var calls atomic.Int32
			engine = budgetEngine(t, backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					run, _, err := engine.Status(core.RunID(input.RunID))
					if err != nil {
						return provider.Turn{}, err
					}
					_, err = engine.ChangeMemoryControl(ctx, memory.ControlChange{ControlKey: memory.ControlKey{
						Workspace: run.Request.Workspace, SessionID: string(run.SessionID)}, RequestID: "during-call", Mode: mode},
						core.MemoryControlAccess{Workspace: true})
					if err != nil {
						return provider.Turn{}, err
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "late-write", Name: "memory_update",
						Arguments: json.RawMessage(`{"scope":"workspace","id":"late","request_id":"late","expected_revision":0,"content":"must not be stored"}`)}}}, nil
				}
				for _, definition := range input.Tools {
					if definition.Name == "memory_update" {
						return provider.Turn{}, core.ErrMemoryLearningDisabled
					}
				}
				return provider.Turn{Text: "done"}, nil
			}})
			input := request(t)
			input.MemoryScope, input.AllowMemoryWrite, input.MaxTurns = "workspace", true, 2
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("a blocked optional write stopped ordinary work: %s", final.Error)
			}
			result := runEvent(t, engine, run.ID, func(e core.Event) bool {
				return e.Message != nil && e.Message.Role == provider.ToolRole
			})
			if !result.Message.IsError || !strings.Contains(result.Message.Content, "memory") {
				t.Fatalf("late memory write succeeded: %+v", result.Message)
			}
			records, err := engine.Memory.Records()
			if err != nil || len(records) != 1 || records[0].Control == nil {
				t.Fatalf("late write reached the memory ledger: %+v %v", records, err)
			}
		})
	}
}

func TestMemoryControlRechecksTypedExtractionOnRetry(t *testing.T) {
	var engine *core.Engine
	var source core.Run
	var calls atomic.Int32
	engine = budgetEngine(t, backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		if input.Messages[0].Content != "extract" {
			return provider.Turn{Text: "done"}, nil
		}
		calls.Add(1)
		if len(input.Tools) != 0 || input.WebSearch != nil || input.ImageGeneration {
			t.Error("typed extraction was offered tools")
		}
		_, err := engine.ChangeMemoryControl(ctx, memory.ControlChange{ControlKey: memory.ControlKey{
			Workspace: source.Request.Workspace, SessionID: string(source.SessionID)}, RequestID: "disable-retry", Mode: memory.MemoryOff},
			core.MemoryControlAccess{Workspace: true})
		if err != nil {
			return provider.Turn{}, err
		}
		return provider.Turn{}, &provider.HTTPError{Status: 503, Code: "server_is_overloaded", HasRetryAfter: true}
	}})
	input := request(t)
	var err error
	source, err = engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	source = completed(t, engine, source.ID)
	event := runEvent(t, engine, source.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.User
	})
	input.RequestID, input.Prompt, input.Mode, input.MaxTurns, input.MaxRetries = "extract-retry", "extract", "plan", 1, 1
	input.MemoryExtraction = &core.MemoryExtraction{SessionID: source.SessionID,
		Sources: []core.MemoryEventReference{{RunID: source.ID, Sequence: event.Sequence}}}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed || calls.Load() != 1 {
		t.Fatalf("disabled extraction retried: state=%s calls=%d error=%s", final.State, calls.Load(), final.Error)
	}
	if _, found := firstKind(runEvents(t, engine, run.ID), "model_recovery"); !found {
		t.Fatal("fixture did not exercise the retry path")
	}
}
