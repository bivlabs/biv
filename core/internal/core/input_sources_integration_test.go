package core_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCanonicalInputsReachTheModelAndNativeReaderAfterSteering(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	original := strings.Repeat("original-byte-", 80000)[:1<<20]
	correction := "Keep the original data and report its last 17 bytes."
	var calls atomic.Int32
	adapter := compactBackend{backend: backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) == 1 && in.Messages[0].Content == original {
			return provider.Turn{Text: "Original input received."}, nil
		}
		type reference struct {
			RunID    string `json:"run_id"`
			Sequence uint64 `json:"sequence"`
			SHA256   string `json:"sha256"`
		}
		var catalog struct {
			Sources []struct {
				Ref        reference `json:"source_ref"`
				Kind       string    `json:"kind"`
				Incomplete bool      `json:"incomplete"`
			} `json:"sources"`
			Latest *reference `json:"latest_correction"`
		}
		var sourceText string
		for _, message := range in.Messages {
			if strings.HasPrefix(message.Content, "\n\nCanonical input sources") {
				sourceText = message.Content
			}
		}
		_, raw, found := strings.Cut(sourceText, "Use read_input for exact bytes of incomplete excerpts.\n")
		if !found || json.Unmarshal([]byte(raw), &catalog) != nil {
			return provider.Turn{}, fmt.Errorf("model did not receive the original input catalog")
		}
		if calls.Add(1) == 1 {
			if len(catalog.Sources) != 2 || catalog.Sources[0].Kind != "history" || !catalog.Sources[0].Incomplete ||
				catalog.Sources[1].Kind != "current_request" {
				return provider.Turn{}, fmt.Errorf("long original was not labeled precisely")
			}
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			ref := catalog.Sources[0].Ref
			args, err := json.Marshal(map[string]any{"run_id": ref.RunID, "sequence": ref.Sequence,
				"sha256": ref.SHA256, "offset_bytes": len(original) - 17, "limit_bytes": 17})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "original-tail", Name: "read_input", Arguments: args}}}, err
		}
		latestPresent := false
		for _, message := range in.Messages {
			latestPresent = latestPresent || message.Role == provider.User && message.Content == correction
		}
		if !latestPresent {
			return provider.Turn{}, fmt.Errorf("latest correction was lost from model context")
		}
		for _, message := range in.Messages {
			if message.ToolCallID != "original-tail" {
				continue
			}
			var page struct {
				Data string `json:"data_base64"`
				EOF  bool   `json:"eof"`
			}
			if message.IsError || json.Unmarshal([]byte(message.Content), &page) != nil {
				return provider.Turn{}, fmt.Errorf("original source reader failed: %s", message.Content)
			}
			bytes, err := base64.StdEncoding.DecodeString(page.Data)
			if err != nil || !page.EOF || string(bytes) != original[len(original)-17:] {
				return provider.Turn{}, fmt.Errorf("original tail changed")
			}
			return provider.Turn{Text: "The original last bytes were read without effects."}, nil
		}
		return provider.Turn{}, fmt.Errorf("reader result disappeared")
	}}, compact: func(context.Context, provider.Input) (provider.Compacted, error) {
		return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Native: &provider.NativeState{
			Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{"type":"compaction","encrypted_content":"input-checkpoint"}`)},
		}}}}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.Mode, input.Prompt = "work", original
	seed, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, seed.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	input.RequestID, input.SessionID, input.Prompt, input.Compact = "continue", seed.SessionID, "Continue the original request.", true
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		state, _, _ := engine.Status(run.ID)
		t.Fatalf("original input did not reach the model: %+v", state)
	}
	if _, err := engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "correction", Text: correction}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if final := completed(t, engine, run.ID); final.State != core.Completed || calls.Load() != 2 {
		t.Fatalf("native input integration failed: %+v calls=%d", final, calls.Load())
	}
}
