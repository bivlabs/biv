package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSourceReferencePersistsWithoutChangingGenerationOrIdempotency(t *testing.T) {
	directory := t.TempDir()
	var calls atomic.Int32
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if len(in.Messages) != 1 || in.Messages[0].Content != "work" {
			return provider.Turn{}, errors.New("generic source reference changed model context")
		}
		return provider.Turn{Text: "done"}, nil
	}}
	config := core.Config{Directory: directory, Credentials: credentials{},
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
	input := request(t)
	origin, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, origin.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	input.RequestID, input.SourceRunID, input.SourceSequence = "citing-run", origin.ID, 1
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Completed || final.Request.SourceRunID != origin.ID ||
		final.Request.SourceSequence != 1 || final.Request.AllowWrite || final.Request.AllowExec {
		t.Fatalf("source reference changed request intent or grants: %+v", final)
	}
	changed := input
	changed.SourceSequence = 2
	if _, err := engine.Submit(t.Context(), changed); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("changed source bypassed request idempotency: %v", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	replayed, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || replayed.Request.SourceRunID != origin.ID || replayed.Request.SourceSequence != 1 ||
		events[0].Run.Request.SourceRunID != origin.ID || events[0].Run.Request.SourceSequence != 1 {
		t.Fatalf("restart lost source metadata: %+v %v", replayed, err)
	}
	repeated, err := engine.Submit(t.Context(), input)
	if err != nil || repeated.ID != run.ID || calls.Load() != 2 {
		t.Fatalf("retransmission repeated work after restart: %+v %v calls=%d", repeated, err, calls.Load())
	}
}

func TestSourceAdmissionRejectsMissingEventsAndOtherWorkspaces(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, _ provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	origin, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, origin.ID)
	for _, tc := range []struct {
		name      string
		id        core.RunID
		sequence  uint64
		workspace string
		want      error
	}{
		{"missing run", "missing", 1, input.Workspace, core.ErrNotFound},
		{"missing event", origin.ID, final.Sequence + 1, input.Workspace, core.ErrInvalid},
		{"other workspace", origin.ID, 1, t.TempDir(), core.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := input
			candidate.RequestID = "rejected"
			candidate.SourceRunID, candidate.SourceSequence, candidate.Workspace = tc.id, tc.sequence, tc.workspace
			if _, err := engine.Submit(t.Context(), candidate); !errors.Is(err, tc.want) {
				t.Fatalf("invalid source admitted: %v", err)
			}
		})
	}
	if calls.Load() != 1 || len(engine.List()) != 1 {
		t.Fatal("rejected source created or executed a run")
	}
	for _, tc := range []struct {
		id       core.RunID
		sequence uint64
	}{{origin.ID, 0}, {"", 1}, {"../source", 1}} {
		input.SourceRunID, input.SourceSequence = tc.id, tc.sequence
		if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid source pair passed parsing: %v", err)
		}
	}
}

func TestChildUsesParentLineageInsteadOfInheritingItsSource(t *testing.T) {
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "coordinator" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	origin, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, origin.ID)
	input.RequestID, input.Prompt = "coordinator", "coordinator"
	input.SourceRunID, input.SourceSequence = origin.ID, 1
	input.MaxTasks, input.TaskTurns = 1, 1
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{
		RequestID: "child", Prompt: "child", MaxTurns: 1, MaxTokens: 64, Timeout: 10})
	if err != nil || child.ParentRunID != parent.ID ||
		child.Request.SourceRunID != "" || child.Request.SourceSequence != 0 {
		t.Fatalf("child independently claimed the root source: %+v %v", child, err)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed {
		t.Fatal(final)
	}
}
