package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestDelegatedImageKeepsItsActualWriteScope(t *testing.T) {
	for _, scope := range []string{"art", "art/original.png"} {
		t.Run(scope, func(t *testing.T) {
			input := request(t)
			input.Auth, input.AllowWrite, input.MaxTasks, input.TaskTurns = provider.OAuth, true, 1, 2
			if err := os.Mkdir(filepath.Join(input.Workspace, "art"), 0700); err != nil {
				t.Fatal(err)
			}
			original := filepath.Join(input.Workspace, "art", "original.png")
			if err := os.WriteFile(original, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			var childCalls atomic.Int32
			var offered atomic.Bool
			data := imageBytes(t)
			engine := budgetEngine(t, imageBackend{backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[0].Content == "work" {
					<-ctx.Done()
					return provider.Turn{}, ctx.Err()
				}
				offered.Store(in.ImageGeneration)
				if childCalls.Add(1) == 1 && in.ImageGeneration {
					return imageTurn(data), nil
				}
				return provider.Turn{Text: "Finished within the assigned scope."}, nil
			}}})
			parent, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{
				RequestID: "image", Prompt: "child", Mode: "work", AllowWrite: true,
				MaxTurns: 2, WriteScope: []string{scope},
			})
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, child.ID); final.State != core.Completed || offered.Load() != (scope == "art") {
				t.Fatalf("child image scope changed: %+v offered=%t", final, offered.Load())
			}
			_, events, _, err := engine.Snapshot(child.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			results := 0
			for _, event := range events {
				if event.Message != nil && event.Message.Role == provider.ToolRole {
					var result savedImage
					if json.Unmarshal([]byte(event.Message.Content), &result) != nil ||
						result.Status != "completed" || !strings.HasPrefix(result.Path, "art/generated-images/") {
						t.Fatalf("image escaped its admitted scope: %+v", event.Message)
					}
					results++
				}
			}
			want := 0
			if scope == "art" {
				want = 1
			}
			if results != want {
				t.Fatalf("child produced %d images, want %d", results, want)
			}
			if _, err := os.Stat(filepath.Join(input.Workspace, "generated-images")); !os.IsNotExist(err) {
				t.Fatalf("child wrote to the unrestricted output directory: %v", err)
			}
			if data, err := os.ReadFile(original); err != nil || string(data) != "keep" {
				t.Fatalf("exact original was changed: %q %v", data, err)
			}
		})
	}
}

func TestCancellingHostedImageKeepsInterruptedOutcomeAndCreatesNoFile(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	engine := budgetEngine(t, imageBackend{backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if err := provider.ReportProgress(ctx, provider.Progress{Kind: provider.ProgressToolCall,
			CallID: "ig_cancel", Name: "image_generation"}); err != nil {
			return provider.Turn{}, err
		}
		close(started)
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}})
	input := request(t)
	input.Auth, input.AllowWrite, input.MaxRetries = provider.OAuth, true, 3
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("image call never started")
	}
	if err := engine.Cancel(run.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Cancelled || calls.Load() != 1 {
		t.Fatalf("cancelled image became success or a retry: %+v calls=%d", final, calls.Load())
	}
	entries, err := os.ReadDir(input.Workspace)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cancelled image left workspace output: %v %v", entries, err)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	previews := 0
	for _, event := range events {
		if event.Kind == "tool_call_preview" && event.ToolPreview != nil && event.ToolPreview.CallID == "ig_cancel" {
			if event.ToolPreview.Complete {
				t.Fatal("cancelled image preview claimed completion")
			}
			previews++
		}
		if event.Kind == "file_write_finished" || event.Message != nil && len(event.Message.ResultImages) != 0 {
			t.Fatal("cancelled image claimed a saved result")
		}
	}
	if previews != 1 {
		t.Fatalf("interrupted image lacks one started preview: %d", previews)
	}
}
