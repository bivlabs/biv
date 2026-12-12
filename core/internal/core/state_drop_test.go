package core_test

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func carriesState(in provider.Input) bool {
	return slices.ContainsFunc(in.Messages, func(message provider.Message) bool { return message.Native != nil })
}

func TestStateTheProviderRefusesIsDroppedAndTheTurnResentOnce(t *testing.T) {
	inputs := make(chan []provider.Message, 8)
	var refusing atomic.Bool
	config := routeConfig(t, inputs, func(in provider.Input) bool { return refusing.Load() && carriesState(in) })
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	next := request(t)
	next.Prompt = "one"
	first, _ := turn(t, engine, next, inputs)
	next.RequestID, next.SessionID, next.Prompt, next.Compact = "two", first.SessionID, "two", true
	turn(t, engine, next, inputs)

	refusing.Store(true)
	next.RequestID, next.Prompt, next.Compact = "three", "three", false
	run, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	third := completed(t, engine, run.ID)
	refused, resent := described(<-inputs), described(<-inputs)
	if third.State != core.Completed || refused != "assistant:+native | user:two | assistant:answer-2+native | user:three" ||
		resent != "user:one | assistant:answer-1 | user:two | assistant:answer-2 | user:three" {
		t.Fatalf("run ended %v after sending %q and then %q", third.State, refused, resent)
	}
	_, events, _, err := engine.Snapshot(third.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var action, reason string
	var drop *core.ProviderStateDrop
	for _, event := range events {
		if event.Recovery != nil {
			action = event.Recovery.Action
		}
		if event.Kind == "context_provider_state_dropped" && event.Checkpoint != nil {
			drop, reason = event.StateDrop, event.Checkpoint.Reason
		}
	}
	if action != "drop_provider_state" || drop == nil || drop.Dropped != 2 || reason != "provider_state_rejected" {
		t.Fatalf("the drop was not recorded: action %q, drop %+v, reason %q", action, drop, reason)
	}

	refusing.Store(false)
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if engine, err = newTestEngine(t, t.Context(), config); err != nil {
		t.Fatal(err)
	}
	next.RequestID, next.Prompt = "four", "four"
	if _, seen := turn(t, engine, next, inputs); seen != "user:one | assistant:answer-1 | user:two | assistant:answer-2 | "+
		"user:three | assistant:answer-3+native | user:four" {
		t.Fatalf("a restart changed the context without the refused state: %s", seen)
	}
}

func TestARefusalThatDroppingStateCannotHealFailsTheRun(t *testing.T) {
	inputs := make(chan []provider.Message, 8)
	var refusing atomic.Bool
	refusing.Store(true)
	engine, err := newTestEngine(t, t.Context(), routeConfig(t, inputs, func(provider.Input) bool { return refusing.Load() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	failed := func(request core.Request, calls int) {
		t.Helper()
		run, err := engine.Submit(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		final := completed(t, engine, run.ID)
		if final.State != core.Failed || final.Failure == nil || final.Failure.Reason != "invalid_encrypted_content" || len(inputs) != calls {
			t.Fatalf("run ended %v with %+v after %d requests, want a named failure after %d",
				final.State, final.Failure, len(inputs), calls)
		}
		for range calls {
			<-inputs
		}
	}
	fresh := request(t)
	fresh.RequestID, fresh.Prompt = "fresh", "fresh"
	failed(fresh, 1)

	refusing.Store(false)
	next := request(t)
	next.Prompt = "one"
	first, _ := turn(t, engine, next, inputs)
	refusing.Store(true)
	next.RequestID, next.SessionID, next.Prompt = "two", first.SessionID, "two"
	failed(next, 2)
}

func TestStateTheProviderRefusedIsNotBroughtBackOnReturn(t *testing.T) {
	inputs := make(chan []provider.Message, 8)
	var refusing atomic.Bool
	engine, err := newTestEngine(t, t.Context(), routeConfig(t, inputs, func(in provider.Input) bool { return refusing.Load() && carriesState(in) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	next := request(t)
	next.Prompt = "one"
	first, _ := turn(t, engine, next, inputs)
	refusing.Store(true)
	next.RequestID, next.SessionID, next.Prompt = "two", first.SessionID, "two"
	run, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if second := completed(t, engine, run.ID); second.State != core.Completed || len(inputs) != 2 {
		t.Fatalf("run ended %v after %d requests: %v", second.State, len(inputs), second.Error)
	}
	<-inputs
	<-inputs
	refusing.Store(false)
	next.RequestID, next.Prompt, next.Model, next.AllowRouteChange = "three", "three", "other", true
	turn(t, engine, next, inputs)
	next.RequestID, next.Prompt, next.Model = "four", "four", "fixture"
	if _, seen := turn(t, engine, next, inputs); seen != "user:one | assistant:answer-1 | user:two | "+
		"assistant:answer-2+native | user:three | assistant:answer-3 | user:four" {
		t.Fatalf("the refused state came back, or the state written after it did not: %s", seen)
	}
}
