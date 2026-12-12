package core_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func modelWaitEvent(ctx context.Context, engine *core.Engine, id core.RunID) error {
	var cursor uint64
	for {
		run, events, changed, err := engine.Snapshot(id, cursor)
		if err != nil {
			return err
		}
		for _, event := range events {
			cursor = event.Sequence
			if event.Kind == "model_wait" {
				return nil
			}
		}
		if run.State != core.Running {
			return fmt.Errorf("run ended before model wait: %s", run.State)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func TestModelAdmissionQueuesProjectOverflowBeforeProviderCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 8)
	release := make(chan struct{})
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		started <- in.Messages[len(in.Messages)-1].Content
		select {
		case <-release:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: credentials{},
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
	for i := 0; i < 2; i++ {
		input.RequestID, input.Prompt = fmt.Sprintf("active-%d", i), fmt.Sprintf("active-%d", i)
		if _, err := engine.Submit(ctx, input); err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("provider fixture did not start")
		}
	}
	input.RequestID, input.Prompt = "waiting", "must-not-call-provider"
	waiting, err := engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	queued := make(chan error, 1)
	go func() { queued <- modelWaitEvent(ctx, engine, waiting.ID) }()
	select {
	case prompt := <-started:
		t.Fatalf("project overflow reached provider before a slot: %s", prompt)
	case err := <-queued:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("neither queued nor started")
	}
	retry, err := engine.Submit(ctx, input)
	if err != nil || retry.ID != waiting.ID {
		t.Fatalf("queued retry changed admission: %+v %v", retry, err)
	}
	if err := engine.Cancel(waiting.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, waiting.ID); final.State != core.Cancelled {
		t.Fatalf("queued cancellation: %s", final.State)
	}
	_, events, _, err := engine.Snapshot(waiting.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "model_request" || event.Kind == "model_metrics" {
			t.Fatal("queued cancellation was counted as an attempted provider call")
		}
	}
	select {
	case <-started:
		t.Fatal("cancelled waiter reached provider")
	default:
	}
	close(release)
}
