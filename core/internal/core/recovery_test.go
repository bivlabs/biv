package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRecoveryRecordsInterruptionWithoutReplayingUnknownToolEffects(t *testing.T) {
	directory := t.TempDir()
	input := request(t)
	input.AllowWrite = true
	run := core.Run{ID: "crashed", SessionID: "session", SessionIndex: 1,
		State: core.Running, Request: input, CreatedAt: time.Unix(1, 0)}
	call := provider.ToolCall{ID: "uncertain", Name: "write_file",
		Arguments: json.RawMessage(`{"path":"unexpected.txt","content":"side effect"}`)}
	var journal bytes.Buffer
	encoder := json.NewEncoder(&journal)
	for _, event := range []core.Event{
		{Sequence: 1, RunID: run.ID, Kind: "state", Run: &run},
		{Sequence: 2, RunID: run.ID, Kind: "message", Message: &provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{call}}},
		{Sequence: 3, RunID: run.ID, Kind: "tool_started", ToolCall: &call},
	} {
		if err := encoder.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	journal.WriteString(`{"sequence":4,"kind":`)
	if err := os.Mkdir(filepath.Join(directory, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "runs", "crashed.jsonl"), journal.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		found := false
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole && message.ToolCallID == "uncertain" && message.IsError {
				found = true
			}
		}
		if !found {
			return provider.Turn{}, errors.New("unknown tool outcome was not preserved")
		}
		return provider.Turn{Text: "inspected"}, nil
	}}
	feed := new(core.CommitFeed)
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{}, Commits: []*core.CommitFeed{feed},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	recovered, _, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || recovered.State != core.Interrupted || recovered.Sequence != 4 {
		t.Fatalf("recovery did not record interruption: %+v %v", recovered, err)
	}
	if marks, _ := feed.Drain(); len(marks) != 1 || marks[run.ID] != (core.CommitMark{Through: 4}) {
		t.Fatalf("missing startup interruption commit: %v", marks)
	}
	next := input
	next.RequestID, next.SessionID, next.AllowWrite = "continue", run.SessionID, false
	continued, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	state := completed(t, engine, continued.ID)
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if state.State != core.Completed || calls.Load() != 1 {
		t.Fatalf("unexpected recovery execution: %+v calls=%d", state, calls.Load())
	}
	if _, err := os.Stat(filepath.Join(input.Workspace, "unexpected.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown tool side effect was replayed: %v", err)
	}
}

func TestLegacyUsageAndDefaultRequestReplayWithoutRewriting(t *testing.T) {
	directory := t.TempDir()
	input := request(t)
	run := core.Run{ID: "legacy", SessionID: "legacy-session", SessionIndex: 1,
		State: core.Completed, Request: input, CreatedAt: time.Unix(1, 0)}
	var journal bytes.Buffer
	if err := json.NewEncoder(&journal).Encode(core.Event{Sequence: 1, RunID: run.ID, Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	journal.WriteString("{\"sequence\":2,\"run_id\":\"legacy\",\"kind\":\"usage\",\"usage\":{\"known\":true,\"input_tokens\":11,\"output_tokens\":2,\"cache_read_tokens\":7}}\n")
	if err := os.Mkdir(filepath.Join(directory, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "runs", "legacy.jsonl")
	if err := os.WriteFile(path, journal.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || len(events) != 2 {
		t.Fatalf("legacy replay: %v %v", events, err)
	}
	usage := events[1].Usage
	if usage == nil || usage.Normalized != nil || usage.InputTokens != 11 ||
		usage.CacheReadTokens != 7 || usage.OutputTokens != 2 || !usage.Known {
		t.Fatalf("legacy numbers were reinterpreted: %+v", usage)
	}
	repeated, err := engine.Submit(t.Context(), input)
	if err != nil || repeated.ID != run.ID || repeated.Request.Cache != "" {
		t.Fatalf("default cache changed old idempotency: %+v %v", repeated, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, journal.Bytes()) {
		t.Fatalf("legacy journal was rewritten: %v", err)
	}
}
