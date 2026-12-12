package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryToolsBindScopeOriginAndPinProjection(t *testing.T) {
	var calls atomic.Int32
	var firstSystem string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			firstSystem = in.System
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "spoof", Name: "memory_update", Arguments: json.RawMessage(`{"scope":"workspace","id":"note","request_id":"spoof","expected_revision":1,"content":"bad","origin":{"kind":"operator"}}`)},
				{ID: "scope", Name: "memory_update", Arguments: json.RawMessage(`{"scope":"user","id":"other","request_id":"widen","content":"bad"}`)},
				{ID: "save", Name: "memory_update", Arguments: json.RawMessage(`{"scope":"workspace","id":"note","request_id":"update","expected_revision":1,"content":"updated-sentinel-42"}`)},
			}}, nil
		case 2:
			if in.System != firstSystem {
				return provider.Turn{}, errors.New("memory mutated the in-flight prefix")
			}
			status := make(map[string]bool)
			for _, message := range in.Messages {
				if message.Role == provider.ToolRole {
					status[message.ToolCallID] = message.IsError
					if message.ToolCallID == "save" {
						var entry memory.Entry
						if err := json.Unmarshal([]byte(message.Content), &entry); err != nil ||
							entry.Origin.Kind != "agent" || entry.Origin.RunID == "" || entry.Origin.ToolCallID != "save" {
							return provider.Turn{}, errors.New("runtime attribution missing from stored result")
						}
					}
				}
			}
			if len(status) != 3 || !status["spoof"] || !status["scope"] || status["save"] {
				return provider.Turn{}, errors.New("memory boundary did not reject spoofing or scope escalation")
			}
		case 3:
			if in.System == firstSystem || !strings.Contains(in.System, "updated-sentinel-42") {
				return provider.Turn{}, errors.New("next run did not project current memory")
			}
		case 4:
			if strings.Contains(in.System, "updated-sentinel-42") {
				return provider.Turn{}, errors.New("disabled memory leaked into system")
			}
			for _, tool := range in.Tools {
				if strings.HasPrefix(tool.Name, "memory_") {
					return provider.Turn{}, errors.New("disabled memory exposed tools")
				}
			}
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	seed := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: input.Workspace, ID: "note"},
		RequestID: "seed", Content: "initial-sentinel-1"}
	if _, err := engine.Memory.Apply(t.Context(), seed, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal(err)
	}
	input.MemoryScope, input.AllowMemoryWrite = "workspace", true
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, first.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	event := runEvent(t, engine, first.ID, func(event core.Event) bool { return event.Memory != nil })
	if len(event.Memory.Entries) != 1 || event.Memory.Entries[0].Revision != 1 ||
		event.Memory.Entries[0].Content != seed.Content || event.Memory.SHA256 == "" {
		t.Fatalf("projection audit changed: %+v", event.Memory)
	}
	stored, err := engine.Memory.Get(seed.Key)
	if err != nil || stored.Origin.RunID != string(first.ID) {
		t.Fatalf("stored origin not bound to run: %+v %v", stored, err)
	}
	input.RequestID, input.SessionID = "next", first.SessionID
	next, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, next.ID).State != core.Completed {
		t.Fatal("next projection failed", err)
	}
	input.RequestID, input.SessionID, input.MemoryScope, input.AllowMemoryWrite = "off", "", "", false
	off, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, off.ID).State != core.Completed || calls.Load() != 4 {
		t.Fatal("disabled projection failed", err)
	}
}

func TestMemoryReadOnlyAndChildGrantBoundaries(t *testing.T) {
	input := request(t)
	input.Mode, input.MemoryScope, input.AllowMemoryWrite = "plan", "user", true
	if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
		t.Fatal("plan gained memory writes", err)
	}
	input.Mode, input.MemoryScope = "work", ""
	if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
		t.Fatal("memory write without scope was accepted", err)
	}
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			for _, tool := range in.Tools {
				if tool.Name == "memory_update" {
					return provider.Turn{}, errors.New("default child inherited memory write")
				}
			}
			return provider.Turn{Text: "read-only"}, nil
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	engine := budgetEngine(t, adapter)
	input.MemoryScope, input.MaxTasks, input.TaskTurns = "user", 1, 1
	root, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Delegate(t.Context(), root.ID, core.TaskRequest{
		RequestID: "child", Prompt: "child", MaxTurns: 1, MaxTokens: 64, Timeout: 10})
	if err != nil || child.Request.AllowMemoryWrite || child.Request.MemoryScope != "user" ||
		completed(t, engine, child.ID).State != core.Completed {
		t.Fatalf("child memory scope/grants changed: %+v %v", child, err)
	}
}
