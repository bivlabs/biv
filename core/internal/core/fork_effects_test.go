package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestForkRepairsUnresolvedCallsWithoutRepeatingPastEffects(t *testing.T) {
	input := request(t)
	input.AllowWrite, input.Prompt = true, "source"
	native := &provider.NativeState{Provider: provider.OpenAI,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"preserve-call"}`)}}
	captured := make(chan provider.Input, 8)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		captured <- in
		if len(in.Messages) == 1 {
			return provider.Turn{Native: native, ToolCalls: []provider.ToolCall{{ID: "past-write", Name: "write_file",
				Arguments: json.RawMessage(`{"path":"marker","content":"source-effect"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	source := submitForkRun(t, engine, input)
	path := filepath.Join(input.Workspace, "marker")
	before, err := os.ReadFile(path)
	if err != nil || string(before) != "source-effect" {
		t.Fatalf("source tool never executed: %q %v", before, err)
	}
	call := runEvent(t, engine, source.ID, func(e core.Event) bool { return e.Message != nil && len(e.Message.ToolCalls) != 0 })
	result := runEvent(t, engine, source.ID, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.ToolRole })
	original, events, _, err := engine.Snapshot(source.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("external-change"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		cut        uint64
		unresolved bool
	}{{"unresolved", call.Sequence, true}, {"resolved", result.Sequence, false}} {
		next := input
		next.RequestID, next.Prompt = tc.name, tc.name
		next.Fork = &core.ForkReference{RunID: source.ID, Sequence: tc.cut}
		branch := submitForkRun(t, engine, next)
		got := forkInput(t, captured, tc.name)
		if len(got.Messages) != 4 || !reflect.DeepEqual(got.Messages[1].Native, native) ||
			got.Messages[2].Role != provider.ToolRole || got.Messages[2].ToolCallID != "past-write" ||
			got.Messages[2].IsError != tc.unresolved {
			t.Fatalf("tool cutoff was not repaired honestly: %+v", got.Messages)
		}
		_, branchEvents, _, err := engine.Snapshot(branch.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range branchEvents {
			if event.Kind == "tool_started" {
				t.Fatal("historical tool was reexecuted")
			}
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != "external-change" {
			t.Fatalf("fork replayed a past write: %q %v", after, err)
		}
	}
	afterRun, afterEvents, _, err := engine.Snapshot(source.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	afterRaw, err := json.Marshal(afterEvents)
	if err != nil || !bytes.Equal(raw, afterRaw) || !reflect.DeepEqual(original, afterRun) {
		t.Fatalf("fork mutated source events or run: %v", err)
	}
}

func TestForkUsesExplicitApprovalPolicyForNewEffects(t *testing.T) {
	for _, sourcePolicy := range []string{"ask", "granted"} {
		t.Run(sourcePolicy, func(t *testing.T) {
			input := request(t)
			input.AllowWrite, input.ApprovalPolicy = true, sourcePolicy
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[len(in.Messages)-1].Content == "branch" {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "new-write", Name: "write_file",
						Arguments: json.RawMessage(`{"path":"branch-marker","content":"new-effect"}`)}}}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}})
			source := submitForkRun(t, engine, input)
			input.RequestID, input.Prompt = "branch", "branch"
			input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
			input.ApprovalPolicy = "ask"
			if sourcePolicy == "ask" {
				input.ApprovalPolicy = "granted"
			}
			branch, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(input.Workspace, "branch-marker")
			if input.ApprovalPolicy == "ask" {
				approval := runEvent(t, engine, branch.ID, func(e core.Event) bool { return e.Approval != nil })
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("branch inherited source approval: %v", err)
				}
				if _, err := engine.DecideApproval(t.Context(), branch.ID, approvalInput(approval, "deny")); err != nil {
					t.Fatal(err)
				}
			}
			if final := completed(t, engine, branch.ID); final.State != core.Completed {
				t.Fatal(final)
			}
			data, err := os.ReadFile(path)
			if input.ApprovalPolicy == "ask" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("denied branch action executed: %v", err)
				}
			} else if err != nil || string(data) != "new-effect" {
				t.Fatalf("explicit branch grant was not used: %q %v", data, err)
			}
		})
	}
}
