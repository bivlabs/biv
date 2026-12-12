package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type describedBackend struct {
	compactBackend
	info provider.ModelInfo
}

func (b describedBackend) DescribeModel(context.Context, string, provider.Credential) (provider.ModelInfo, error) {
	return b.info, nil
}

type compactionRecord struct {
	count  atomic.Int32
	source atomic.Int32
	reason atomic.Value
}

func reported(total int64) provider.Usage {
	output := int64(1)
	input := total - output
	return provider.Usage{Known: true, Normalized: &provider.TokenUsage{TotalInputTokens: &input, OutputTokens: &output}}
}

func readCall(id string) []provider.ToolCall {
	return []provider.ToolCall{{ID: id, Name: "read_file", Arguments: json.RawMessage(`{"path":"note.txt"}`)}}
}

func automaticEngine(t *testing.T, input core.Request, window int64, turn func(int32, provider.Input) (provider.Turn, error)) (*core.Engine, string, *compactionRecord) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(input.Workspace, "note.txt"), []byte("tool-result"), 0o600); err != nil {
		t.Fatal(err)
	}
	directory, record := t.TempDir(), &compactionRecord{}
	var calls atomic.Int32
	adapter := describedBackend{info: provider.ModelInfo{Model: input.Model, RequestedModel: input.Model,
		Native: []byte(`{"unknown":true}`), ContextWindowTokens: &window, MaxContextWindowTokens: &window},
		compactBackend: compactBackend{
			backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) { return turn(calls.Add(1), in) }},
			compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
				record.count.Add(1)
				record.source.Store(int32(len(in.Messages)))
				record.reason.Store(in.CompactReason)
				return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "summary"}}}, nil
			}}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine, directory, record
}

func contextChecks(t *testing.T, directory string, id core.RunID) []core.ContextCheck {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "runs", string(id)+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var checks []core.ContextCheck
	for _, line := range bytes.Split(data, []byte("\n")) {
		var event struct {
			Context *core.ContextCheck `json:"context"`
		}
		if json.Unmarshal(line, &event) == nil && event.Context != nil {
			checks = append(checks, *event.Context)
		}
	}
	return checks
}

func TestAutomaticCompactionStartsAtTheModelWindowMinusTheReserve(t *testing.T) {
	const window = 20000
	trigger := int64(window - core.DefaultCompactionReserveTokens)
	for _, test := range []struct {
		name        string
		mode        string
		reported    int64
		compactions int32
		trigger     int64
	}{
		{"below the trigger", "", trigger - 200, 0, trigger},
		{"past the trigger", "", trigger + 200, 1, trigger},
		{"off", core.CompactionOff, trigger + 200, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.MaxTokens, input.Compaction = 0, test.mode
			engine, directory, record := automaticEngine(t, input, window, func(n int32, _ provider.Input) (provider.Turn, error) {
				if n == 1 {
					return provider.Turn{ToolCalls: readCall("read"), Usage: reported(test.reported)}, nil
				}
				return provider.Turn{Text: "done"}, nil
			})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed || record.count.Load() != test.compactions {
				t.Fatalf("run %+v after %d compactions", final, record.count.Load())
			}
			checks := contextChecks(t, directory, run.ID)
			if len(checks) < 2 || checks[1].CompactAtTokens != test.trigger ||
				test.compactions == 1 && (checks[1].Reason != "reported_tokens" || record.reason.Load() != "reported_tokens") {
				t.Fatalf("context checks %+v", checks)
			}
		})
	}
}

func TestAutomaticCompactionKeepsTheRecentTailVerbatim(t *testing.T) {
	for _, test := range []struct {
		name   string
		keep   int64
		source int32
	}{
		{"default tail", 0, 1},
		{"no room for a tail", 1, 7},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.MaxTokens, input.MaxTurns, input.CompactionKeep = 0, 0, test.keep
			engine, _, record := automaticEngine(t, input, 20000, func(n int32, _ provider.Input) (provider.Turn, error) {
				switch {
				case n < 4:
					return provider.Turn{ToolCalls: readCall(fmt.Sprintf("read-%d", n)), Usage: reported(100)}, nil
				case n == 4:
					return provider.Turn{ToolCalls: readCall("read-4"), Usage: reported(20000)}, nil
				}
				return provider.Turn{Text: "done"}, nil
			})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed || record.count.Load() != 1 ||
				record.source.Load() != test.source {
				t.Fatalf("run %+v: %d compactions summarized %d messages, want %d",
					final, record.count.Load(), record.source.Load(), test.source)
			}
		})
	}
}

func TestAContextWindowRefusalCompactsOnceAndResends(t *testing.T) {
	for _, test := range []struct {
		name     string
		refusals int32
		state    core.State
	}{
		{"resent after compaction", 1, core.Completed},
		{"refused again", 2, core.Failed},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.MaxTokens = 0
			var refused atomic.Int32
			engine, _, record := automaticEngine(t, input, 1_000_000, func(n int32, _ provider.Input) (provider.Turn, error) {
				if n == 1 {
					return provider.Turn{ToolCalls: readCall("read"), Usage: reported(100)}, nil
				}
				if refused.Load() < test.refusals {
					refused.Add(1)
					return provider.Turn{}, &provider.HTTPError{Status: 400, Code: "context_length_exceeded"}
				}
				return provider.Turn{Text: "done"}, nil
			})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != test.state || record.count.Load() != 1 || record.reason.Load() != "context_overflow" ||
				test.state == core.Failed && (final.Failure == nil || final.Failure.Category != "context_limit") {
				t.Fatalf("run %+v after %d compactions", final, record.count.Load())
			}
		})
	}
}

func TestAutomaticCompactionLeavesAnUncompactedSessionAlonePastAPrefixChange(t *testing.T) {
	for _, test := range []struct {
		name        string
		compactAt   int64
		compactions int32
	}{
		{"automatic", 0, 0},
		{"explicit control", 1_000_000, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.MaxTokens, input.CompactAtTokens = 0, test.compactAt
			input.Mode, input.AllowWrite, input.AllowExec, input.AllowMemoryWrite = "plan", false, false, false
			engine, _, record := automaticEngine(t, input, 20000, func(int32, provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: "plan", Usage: reported(100)}, nil
			})
			first, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, first.ID); final.State != core.Completed {
				t.Fatalf("plan run %+v", final)
			}
			input.RequestID, input.SessionID, input.Mode, input.AllowWrite = "build", first.SessionID, "work", true
			next, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, next.ID); final.State != core.Completed || record.count.Load() != test.compactions {
				t.Fatalf("build run %+v after %d compactions", final, record.count.Load())
			}
		})
	}
}
