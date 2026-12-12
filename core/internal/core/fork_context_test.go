package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestForkCheckpointCutAndBranchCheckpointSurviveRestart(t *testing.T) {
	input := request(t)
	input.Prompt = "earlier"
	summary := provider.Message{Role: provider.Assistant, Native: &provider.NativeState{
		Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{"type":"compaction","encrypted_content":"opaque-summary"}`)},
	}}
	captured := make(chan provider.Input, 16)
	var compactions atomic.Int32
	adapter := compactBackend{
		backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			captured <- in
			return provider.Turn{Text: "answer"}, nil
		}},
		compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
			if compactions.Add(1) == 2 {
				if len(in.Messages) != 4 || !reflect.DeepEqual(in.Messages[0], summary) ||
					!strings.HasPrefix(in.Messages[1].Content, "\n\nCanonical input sources") ||
					in.Messages[2].Content != "source" || in.Messages[3].Content != "answer" {
					return provider.Compacted{}, errors.New("branch compaction lost source checkpoint")
				}
				for _, tool := range in.Tools {
					if tool.Name == "write_file" {
						return provider.Compacted{}, errors.New("branch grants changed compaction prefix")
					}
				}
			}
			return provider.Compacted{Messages: []provider.Message{summary}}, nil
		},
	}
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	first := submitForkRun(t, engine, input)
	input.RequestID, input.SessionID, input.Prompt, input.Compact = "source", first.SessionID, "source", true
	source := submitForkRun(t, engine, input)
	checkpoint := runEvent(t, engine, source.ID, func(e core.Event) bool { return e.Checkpoint != nil })
	for _, tc := range []struct {
		name string
		cut  uint64
		want []string
	}{
		{"before", checkpoint.Sequence - 1, []string{"earlier", "answer", "source", "before"}},
		{"at", checkpoint.Sequence, []string{"", "source", "at"}},
	} {
		fork := input
		fork.RequestID, fork.SessionID, fork.Prompt, fork.Compact = tc.name, "", tc.name, false
		fork.Fork = &core.ForkReference{RunID: source.ID, Sequence: tc.cut}
		submitForkRun(t, engine, fork)
		got := forkInput(t, captured, tc.name)
		assertForkMessages(t, got, tc.want)
		if tc.name == "at" && !reflect.DeepEqual(got.Messages[0], summary) {
			t.Fatal("native checkpoint payload changed at cutoff")
		}
	}
	input.RequestID, input.SessionID, input.Prompt = "branch", "", "branch"
	input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
	input.AllowWrite = true
	input, err = core.ParseRequest(input)
	if err != nil {
		t.Fatalf("explicit fork compaction rejected: %v", err)
	}
	branch := submitForkRun(t, engine, input)
	if compactions.Load() != 2 {
		t.Fatal("fork compaction did not run exactly once")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	input.RequestID, input.SessionID, input.Prompt, input.Fork, input.Compact = "resumed", branch.SessionID, "resumed", nil, false
	submitForkRun(t, engine, input)
	got := forkInput(t, captured, "resumed")
	assertForkMessages(t, got, []string{"", "branch", "answer", "resumed"})
	if !reflect.DeepEqual(got.Messages[0], summary) || compactions.Load() != 2 {
		t.Fatal("restart lost or repeated the branch checkpoint")
	}
}
