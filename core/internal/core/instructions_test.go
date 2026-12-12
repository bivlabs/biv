package core_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSteeringPreservesTheCompleteToolBatch(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	data := imageBytes(t)
	var ref images.Ref
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "a", Name: "list_files", Arguments: []byte(`{"path":"."}`)},
				{ID: "b", Name: "list_files", Arguments: []byte(`{"path":"."}`)},
			}}, nil
		}
		if len(in.Messages) != 5 || in.Messages[1].Role != provider.Assistant ||
			in.Messages[2].ToolCallID != "a" || in.Messages[3].ToolCallID != "b" ||
			in.Messages[4].Content != "new task" || in.Messages[4].Role != provider.User ||
			len(in.Messages[4].Images) != 1 || in.Messages[4].Images[0] != ref ||
			!bytes.Equal(in.ImageData[ref.ID], data) {
			return provider.Turn{}, errors.New("instruction split or discarded the tool batch")
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	var err error
	ref, err = engine.Images.Put(t.Context(), "steer.png", data)
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), request(t))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}
	if _, err := engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "steer", Text: "new task", Images: []images.Ref{ref}}); err != nil {
		t.Fatal(err)
	}
	changed := ref
	changed.Name = "different.png"
	if _, err := engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "steer", Text: "new task", Images: []images.Ref{changed}}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("instruction ID accepted changed image selection: %v", err)
	}
	close(release)
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("tool-boundary steering failed: %+v", final)
	}
}

func TestUnappliedInstructionSurvivesRestartAndExplicitContinuation(t *testing.T) {
	started := make(chan struct{})
	data := imageBytes(t)
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		close(started)
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := engine.Images.Put(t.Context(), "pending.png", data)
	if err != nil {
		t.Fatal(err)
	}
	input := request(t)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}
	if _, err := engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "pending", Text: "preserve this decision", Images: []images.Ref{ref}}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	config.Backends[provider.OpenAI] = backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) != 3 || in.Messages[1].Content != "preserve this decision" ||
			len(in.Messages[1].Images) != 1 || in.Messages[1].Images[0] != ref ||
			!bytes.Equal(in.ImageData[ref.ID], data) {
			return provider.Turn{}, errors.New("accepted pending input was not restored")
		}
		return provider.Turn{Text: "restored"}, nil
	}}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input.RequestID, input.SessionID = "continue", run.SessionID
	next, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, next.ID); final.State != core.Completed {
		t.Fatalf("pending input continuation failed: %+v", final)
	}
}
