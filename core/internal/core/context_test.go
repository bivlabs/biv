package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type compactBackend struct {
	backend
	compact func(context.Context, provider.Input) (provider.Compacted, error)
}

func (b compactBackend) Compact(ctx context.Context, in provider.Input) (provider.Compacted, error) {
	return b.compact(ctx, in)
}

func TestCompactionPreservesToolTailAndReplaysCheckpointAfterRestart(t *testing.T) {
	directory := t.TempDir()
	input := request(t)
	input.CompactAtTokens = 100
	if err := os.WriteFile(filepath.Join(input.Workspace, "note.txt"), []byte("durable-tool-result"), 0600); err != nil {
		t.Fatal(err)
	}
	native := &provider.NativeState{Provider: provider.OpenAI,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"preserved-tail","extra":1}`)}}
	summary := provider.Message{Role: provider.Assistant, Native: &provider.NativeState{Provider: provider.OpenAI,
		Blocks: []json.RawMessage{json.RawMessage(`{"type":"compaction","encrypted_content":"checkpoint"}`)}}}
	tokens, output := int64(101), int64(4)
	var calls, compactions atomic.Int32
	var originalPrefix provider.Input
	adapter := compactBackend{
		backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			n := calls.Add(1)
			if n == 1 {
				originalPrefix = in
				return provider.Turn{Native: native, Usage: provider.Usage{Known: true,
					Normalized: &provider.TokenUsage{TotalInputTokens: &tokens, OutputTokens: &output}},
					ToolCalls: []provider.ToolCall{{ID: "read-once", Name: "read_file", Arguments: json.RawMessage(`{"path":"note.txt"}`)}}}, nil
			}
			if len(in.Messages) < 4 || !reflect.DeepEqual(in.Messages[0], summary) ||
				!strings.HasPrefix(in.Messages[1].Content, "\n\nCanonical input sources") ||
				!reflect.DeepEqual(in.Messages[2].Native, native) || len(in.Messages[2].ToolCalls) != 1 || in.Messages[2].ToolCalls[0].ID != "read-once" ||
				in.Messages[3].ToolCallID != "read-once" || in.Messages[3].Content != "durable-tool-result" {
				return provider.Turn{}, errors.New("compacted prefix or complete tool tail was lost")
			}
			if n == 2 && len(in.Messages) != 4 {
				return provider.Turn{}, errors.New("compaction did not restore canonical input references")
			}
			if n == 3 && (len(in.Messages) != 6 || in.Messages[5].Content != "continue-after-restart") {
				return provider.Turn{}, errors.New("checkpoint did not replace the old context on restart")
			}
			return provider.Turn{Text: "done"}, nil
		}},
		compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
			compactions.Add(1)
			if !reflect.DeepEqual(in.Messages, originalPrefix.Messages) || in.System != originalPrefix.System ||
				!reflect.DeepEqual(in.Tools, originalPrefix.Tools) || in.MaxTokens != 4096 {
				return provider.Compacted{}, errors.New("compaction split a tool round or changed its prefix")
			}
			return provider.Compacted{Messages: []provider.Message{summary}}, nil
		},
	}
	config := core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if run := completed(t, engine, first.ID); run.State != core.Completed {
		t.Fatalf("tool continuation failed: %+v", run)
	}
	path := filepath.Join(directory, "runs", string(first.ID)+".jsonl")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	input.RequestID, input.SessionID, input.Prompt, input.CompactAtTokens = "resumed", first.SessionID, "continue-after-restart", 0
	next, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if run := completed(t, engine, next.ID); run.State != core.Completed || calls.Load() != 3 || compactions.Load() != 1 {
		t.Fatalf("restart replayed work or lost context: %+v model=%d compact=%d", run, calls.Load(), compactions.Load())
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("source journal was rewritten: %v", err)
	}
}

func TestCompactionFailureAndCancellationLeaveOriginalContext(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "failure", true: "cancel"}[cancelRun], func(t *testing.T) {
			started := make(chan struct{})
			var calls atomic.Int32
			adapter := compactBackend{
				backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
					calls.Add(1)
					if in.Messages[0].Content != "original-task" {
						return provider.Turn{}, errors.New("original context disappeared")
					}
					return provider.Turn{Text: "done"}, nil
				}},
				compact: func(ctx context.Context, _ provider.Input) (provider.Compacted, error) {
					close(started)
					if cancelRun {
						<-ctx.Done()
						return provider.Compacted{}, ctx.Err()
					}
					return provider.Compacted{Usage: provider.Usage{Known: true, InputTokens: 10}}, provider.ErrCompaction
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
			input.Prompt = "original-task"
			first, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			completed(t, engine, first.ID)
			input.RequestID, input.SessionID, input.Compact = "compact-fails", first.SessionID, true
			second, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("compaction did not start")
			}
			want := core.Failed
			if cancelRun {
				want = core.Cancelled
				if err := engine.Cancel(second.ID); err != nil {
					t.Fatal(err)
				}
			}
			if final := completed(t, engine, second.ID); final.State != want {
				t.Fatalf("failed compaction became success: %+v", final)
			}
			_, events, _, err := engine.Snapshot(second.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			usageRecorded := false
			for _, event := range events {
				if event.Checkpoint != nil {
					t.Fatal("failed summary replaced history")
				}
				if event.Purpose == "compaction" && event.Usage != nil {
					usageRecorded = true
					if !cancelRun && event.Usage.InputTokens != 10 {
						t.Fatal("billable failed summary usage was lost")
					}
				}
			}
			if !usageRecorded {
				t.Fatal("compaction accounting event missing")
			}
			input.RequestID, input.Compact = "continue-original", false
			third, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, third.ID); final.State != core.Completed || calls.Load() != 2 {
				t.Fatalf("failed summary lost or replayed original work: %+v calls=%d", final, calls.Load())
			}
		})
	}
}

func TestContextByteBudgetRejectsBeforeModelCall(t *testing.T) {
	input := request(t)
	input.ContextBytes, input.Prompt = 1024, strings.Repeat("x", 2048)
	var called atomic.Bool
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		called.Store(true)
		return provider.Turn{}, nil
	}}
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
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed || called.Load() {
		t.Fatalf("oversized input reached the model: %+v", final)
	}
}
