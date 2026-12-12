package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSharedWorkspaceWriterBlocksSiblingAdmissionAndParentMutation(t *testing.T) {
	parentStarted, parentRelease := make(chan struct{}), make(chan struct{})
	childStarted, childRelease := make(chan struct{}), make(chan struct{})
	var parents atomic.Int32
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "writer" {
			close(childStarted)
			select {
			case <-childRelease:
				return provider.Turn{Text: "writer-done"}, nil
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		switch parents.Add(1) {
		case 1:
			close(parentStarted)
			select {
			case <-parentRelease:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "parent-write", Name: "write_file",
				Arguments: []byte(`{"path":"parent.txt","content":"must-not-write"}`)}}}, nil
		case 2:
			guarded := false
			for _, message := range in.Messages {
				if message.ToolCallID == "parent-write" {
					guarded = message.IsError
				}
			}
			if !guarded {
				return provider.Turn{}, errors.New("parent mutation was not fenced")
			}
			return provider.Turn{Text: "waiting"}, nil
		default:
			return provider.Turn{Text: "guarded"}, nil
		}
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.AllowWrite, input.MaxTurns, input.MaxTasks, input.TaskTurns = true, 3, 2, 2
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-parentStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("parent did not start")
	}
	task := core.TaskRequest{RequestID: "writer", Prompt: "writer", Mode: "work", AllowWrite: true,
		MaxTurns: 1, MaxTokens: 64, Timeout: input.Timeout}
	if _, err := engine.Delegate(t.Context(), parent.ID, task); err != nil {
		t.Fatal(err)
	}
	select {
	case <-childStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not start")
	}
	task.RequestID = "second-writer"
	if _, err := engine.Delegate(t.Context(), parent.ID, task); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("two writers were admitted concurrently: %v", err)
	}
	close(parentRelease)
	result := runEvent(t, engine, parent.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.ToolCallID == "parent-write"
	})
	if !result.Message.IsError {
		t.Fatal("parent write bypassed the active delegated writer")
	}
	if _, err := os.Stat(filepath.Join(input.Workspace, "parent.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied write still affected the workspace: %v", err)
	}
	close(childRelease)
	if final := completed(t, engine, parent.ID); final.State != core.Completed {
		t.Fatalf("writer coordination failed: %+v", final)
	}
}
