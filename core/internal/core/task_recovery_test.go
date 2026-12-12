package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCancelledTaskDeliverySurvivesRestartWithoutReexecutionOrDuplicateAdoption(t *testing.T) {
	childStarted := make(chan struct{})
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			close(childStarted)
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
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
	input := request(t)
	input.MaxTasks, input.TaskTurns = 1, 1
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{
		RequestID: "child", Prompt: "child", MaxTurns: 1, MaxTokens: 64, Timeout: input.Timeout})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-childStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not start")
	}
	if err := engine.Cancel(parent.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, parent.ID); final.State != core.Cancelled {
		t.Fatal(final)
	}
	if final := completed(t, engine, child.ID); final.State != core.Cancelled {
		t.Fatalf("parent cancellation did not reach child: %+v", final)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	config.Backends[provider.OpenAI] = backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[len(in.Messages)-1].Content != "inspect" {
			return provider.Turn{}, errors.New("new user request was not last")
		}
		found := false
		for _, message := range in.Messages[:len(in.Messages)-1] {
			if strings.Contains(message.Content, string(child.ID)) && strings.Contains(message.Content, `"state":"cancelled"`) {
				found = true
			}
		}
		if !found {
			return provider.Turn{}, errors.New("durable cancelled child result was lost")
		}
		return provider.Turn{Text: "inspected"}, nil
	}}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	input.SessionID, input.Prompt, input.MaxTasks, input.TaskTurns = parent.SessionID, "inspect", 0, 0
	for i, id := range []string{"resume", "again"} {
		input.RequestID = id
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, run.ID); final.State != core.Completed {
			t.Fatal(final)
		}
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		adoptions := 0
		for _, event := range events {
			if event.Kind == "task_result" {
				adoptions++
			}
		}
		if adoptions != 1-i {
			t.Fatalf("completion delivered more than once: run=%d adoptions=%d", i, adoptions)
		}
	}
}

func TestTaskControlsRejectCrossRootAndAncestorWaits(t *testing.T) {
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.MaxTasks, input.TaskTurns = 1, 1
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	input.RequestID = "other-root"
	other, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{
		RequestID: "child", Prompt: "child", MaxTurns: 1, MaxTokens: 64, Timeout: input.Timeout})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.TaskStatus(t.Context(), other.ID, child.ID, false); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("cross-root task data was exposed: %v", err)
	}
	if _, err := engine.TaskStatus(t.Context(), child.ID, parent.ID, true); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("ancestor wait could form a cycle: %v", err)
	}
	if _, err := engine.MessageTask(t.Context(), other.ID, core.TaskMessageRequest{
		RequestID: "wrong-root", To: child.ID, Text: "unexpected"}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("cross-root message accepted: %v", err)
	}
	if err := engine.CancelTask(t.Context(), child.ID, parent.ID); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("child could cancel its ancestor: %v", err)
	}
}
