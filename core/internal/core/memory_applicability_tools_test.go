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

func TestModelUserMemoryChangesRequireConfirmationExceptRetraction(t *testing.T) {
	for _, action := range []string{"revise", "retract"} {
		t.Run(action, func(t *testing.T) {
			var calls atomic.Int32
			var arguments json.RawMessage
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "change", Name: "memory_update", Arguments: arguments}}}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			key := memory.Key{Scope: "user", ID: "existing"}
			prior, err := engine.UpdateMemory(t.Context(), memory.Change{Key: key, RequestID: "existing", Content: "Existing shared note."})
			if err != nil {
				t.Fatal(err)
			}
			change := memory.Change{Key: key, RequestID: "model", ExpectedRevision: prior.Revision, Content: "New project-specific text."}
			if action == "retract" {
				change.Content, change.Retract = "", true
			}
			arguments, err = json.Marshal(change)
			if err != nil {
				t.Fatal(err)
			}
			input := request(t)
			input.MemoryScope, input.AllowMemoryWrite = "user", true
			run, err := engine.Submit(t.Context(), input)
			if err != nil || completed(t, engine, run.ID).State != core.Completed {
				t.Fatalf("optional memory control stopped normal work: %v", err)
			}
			results := 0
			for _, event := range runEvents(t, engine, run.ID) {
				if message := event.Message; message != nil && message.Role == provider.ToolRole {
					results++
					if action == "revise" {
						if !message.IsError || !strings.Contains(message.Content, core.ErrGlobalMemoryApplication.Error()) {
							t.Fatalf("model user revision bypassed confirmation: %+v", message)
						}
					} else if message.IsError {
						t.Fatalf("model user retraction was refused: %+v", message)
					}
				}
			}
			current, err := engine.Memory.Get(key)
			if err != nil || results != 1 || calls.Load() != 2 ||
				action == "revise" && (current.Revision != prior.Revision || current.Content != prior.Content) ||
				action == "retract" && (!current.Retracted || current.Revision == prior.Revision) {
				t.Fatalf("model mutation outcome changed: %+v results=%d calls=%d error=%v", current, results, calls.Load(), err)
			}
			if action == "revise" {
				managed, err := engine.UpdateMemory(t.Context(), memory.Change{Key: key, RequestID: "operator",
					ExpectedRevision: prior.Revision, Content: "Explicitly managed shared note."})
				if err != nil || managed.Scope != "user" || managed.Origin.Kind != "operator" {
					t.Fatalf("the model boundary blocked explicit administration: %+v %v", managed, err)
				}
			}
		})
	}
}

func TestModelReplaysAnAlreadyCommittedUserWriteWithoutReactivatingIt(t *testing.T) {
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var calls atomic.Int32
	var arguments json.RawMessage
	engine := budgetEngine(t, backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "retry", Name: "memory_update", Arguments: arguments}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	key := memory.Key{Scope: "user", ID: "existing"}
	prior, err := engine.UpdateMemory(t.Context(), memory.Change{Key: key, RequestID: "existing", Content: "Existing shared note."})
	if err != nil {
		t.Fatal(err)
	}
	change := memory.Change{Key: key, RequestID: "old-write", ExpectedRevision: prior.Revision, Content: "Previously committed text."}
	arguments, err = json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.MemoryScope, input.AllowMemoryWrite = "user", true
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	committed, err := engine.Memory.Apply(t.Context(), change,
		memory.Origin{Kind: "agent", RunID: string(run.ID), ToolCallID: "original"})
	if err != nil {
		t.Fatal(err)
	}
	withdrawn, err := engine.UpdateMemory(t.Context(), memory.Change{Key: key, RequestID: "withdraw",
		ExpectedRevision: committed.Revision, Retract: true})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	if completed(t, engine, run.ID).State != core.Completed {
		t.Fatal("committed receipt replay stopped the run")
	}
	results := 0
	for _, event := range runEvents(t, engine, run.ID) {
		if message := event.Message; message != nil && message.Role == provider.ToolRole {
			results++
			var saved memory.Entry
			if message.IsError || json.Unmarshal([]byte(message.Content), &saved) != nil ||
				saved.Key != key || saved.Revision != committed.Revision || saved.Origin.ToolCallID != "original" {
				t.Fatalf("old user receipt was rebound or refused: %+v", message)
			}
		}
	}
	current, err := engine.Memory.Get(key)
	if err != nil || results != 1 || current.Revision != withdrawn.Revision || !current.Retracted {
		t.Fatalf("receipt replay reactivated a user record: %+v %v", current, err)
	}
}
