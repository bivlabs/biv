package scheduling

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelSchedulerCooldownSharesOnlyExactRouteAndExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{4, 4, 4})
		cold := modelTestCall("a", "shared")
		start := time.Now()
		s.DeferRoute(cold, time.Second)
		first := modelTestQueue(t, s, context.Background(), cold)
		otherWorkspace := cold
		otherWorkspace.Workspace = "b"
		second := modelTestQueue(t, s, context.Background(), otherWorkspace)
		for _, changed := range []string{"provider", "auth", "binding"} {
			call := cold
			switch changed {
			case "provider":
				call.Provider = provider.Anthropic
			case "auth":
				call.Auth = provider.OAuth
			case "binding":
				call.BindingID = "independent"
			}
			modelTestAcquire(t, s, call)()
		}
		snapshot := s.Snapshot("")
		if len(snapshot.Active) != 0 || len(snapshot.Waiting) != 2 {
			t.Fatalf("cooldown occupies a slot: %+v", snapshot)
		}
		for _, wait := range snapshot.Waiting {
			if wait.Reason != "provider_backoff" || wait.RetryAt == nil || !wait.RetryAt.Equal(start.Add(time.Second)) {
				t.Fatalf("cooldown metadata: %+v", wait)
			}
		}
		*snapshot.Waiting[0].RetryAt = start.Add(time.Hour)
		if actual := s.Snapshot("a"); !actual.Waiting[0].RetryAt.Equal(start.Add(time.Second)) {
			t.Fatal("snapshot retry timestamp aliases live cooldown")
		}
		firstRelease := modelTestGranted(t, first)
		secondRelease := modelTestGranted(t, second)
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Fatalf("cooldown expired after %v, want 1s", elapsed)
		}
		firstRelease()
		secondRelease()
		modelTestAcquire(t, s, cold)()
	})
}

func TestModelSchedulerCooldownExtendsNeverShortensAndUsesEarliestExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{2, 2, 2})
		firstCall, secondCall := modelTestCall("a", "first"), modelTestCall("b", "second")
		start := time.Now()
		s.DeferRoute(firstCall, time.Second)
		s.DeferRoute(secondCall, 2*time.Second)
		first := modelTestQueue(t, s, context.Background(), firstCall)
		second := modelTestQueue(t, s, context.Background(), secondCall)
		<-time.After(500 * time.Millisecond)
		s.DeferRoute(firstCall, 3*time.Second)
		s.DeferRoute(firstCall, time.Millisecond)
		s.DeferRoute(firstCall, 0)
		s.DeferRoute(firstCall, -time.Second)
		if snapshot := s.Snapshot("a"); snapshot.Waiting[0].RetryAt == nil ||
			!snapshot.Waiting[0].RetryAt.Equal(start.Add(3500*time.Millisecond)) {
			t.Fatalf("cooldown shortened: %+v", snapshot)
		}
		secondRelease := modelTestGranted(t, second)
		if elapsed := time.Since(start); elapsed != 2*time.Second {
			t.Fatalf("earliest route woke at %v, want 2s", elapsed)
		}
		secondRelease()
		firstRelease := modelTestGranted(t, first)
		if elapsed := time.Since(start); elapsed != 3500*time.Millisecond {
			t.Fatalf("extended route woke at %v, want 3.5s", elapsed)
		}
		firstRelease()
	})
}

func TestModelSchedulerCooldownCancellationLeavesSharedBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 1})
		call := modelTestCall("a", "route")
		start := time.Now()
		s.DeferRoute(call, time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		waiter := modelTestQueue(t, s, ctx, call)
		cancel()
		if result := modelTestReceive(t, waiter.result); !errors.Is(result.err, context.Canceled) || result.release != nil {
			t.Fatalf("cooldown cancellation: %+v", result)
		}
		next := modelTestQueue(t, s, context.Background(), call)
		modelTestGranted(t, next)()
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Fatalf("cancellation changed shared cooldown: %v", elapsed)
		}
	})
}

func TestModelSchedulerEligibleRouteBypassesQueuedBackoffOnRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 1})
		holder := modelTestAcquire(t, s, modelTestCall("holder", "warm"))
		cold := modelTestCall("a", "cold")
		s.DeferRoute(cold, time.Second)
		first := modelTestQueue(t, s, context.Background(), cold)
		second := modelTestQueue(t, s, context.Background(), modelTestCall("a", "warm"))
		holder()
		modelTestGranted(t, second)()
		modelTestGranted(t, first)()
	})
}

func TestModelSchedulerCooldownWithoutWaitersDoesNotBlockAfterExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 1})
		call := modelTestCall("a", "route")
		s.DeferRoute(call, time.Second)
		<-time.After(2 * time.Second)
		synctest.Wait()
		modelTestAcquire(t, s, call)()
	})
}
