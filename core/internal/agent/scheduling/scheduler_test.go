package scheduling

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
)

type modelTestResult struct {
	release func()
	err     error
}

type modelTestWaiter struct {
	result chan modelTestResult
	notes  chan ModelWait
}

func modelTestScheduler(t *testing.T, limits ModelConcurrency) *Scheduler {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := New(ctx, limits, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func modelTestCall(workspace, binding string) ModelCall {
	return ModelCall{
		RunID: "run", Workspace: workspace, Provider: provider.OpenAI,
		Auth: provider.APIKey, BindingID: binding, Purpose: "generation",
	}
}

func modelTestReceive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case value := <-ch:
		return value
	case <-timer.C:
		t.Fatal("scheduler operation did not complete")
		var zero T
		return zero
	}
}

func modelTestAcquire(t *testing.T, s *Scheduler, call ModelCall) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	release, err := s.Acquire(ctx, call, func(wait ModelWait) error {
		t.Errorf("direct acquisition unexpectedly emitted %q", wait.State)
		return nil
	})
	if err != nil {
		t.Fatalf("direct acquisition: %v", err)
	}
	return release
}

func modelTestQueue(t *testing.T, s *Scheduler, ctx context.Context, call ModelCall) modelTestWaiter {
	t.Helper()
	waiter := modelTestWaiter{make(chan modelTestResult, 1), make(chan ModelWait, 3)}
	go func() {
		release, err := s.Acquire(ctx, call, func(note ModelWait) error {
			waiter.notes <- note
			return nil
		})
		waiter.result <- modelTestResult{release, err}
	}()
	if note := modelTestReceive(t, waiter.notes); note.State != "waiting" || note.Purpose != call.Purpose {
		t.Fatalf("initial wait notification: %+v", note)
	}
	synctest.Wait()
	return waiter
}

func modelTestGranted(t *testing.T, waiter modelTestWaiter) func() {
	t.Helper()
	result := modelTestReceive(t, waiter.result)
	if result.err != nil || result.release == nil {
		t.Fatalf("grant: release present %t, error %v", result.release != nil, result.err)
	}
	if note := modelTestReceive(t, waiter.notes); note.State != "admitted" {
		t.Fatalf("terminal notification: %+v", note)
	}
	return result.release
}

func TestModelSchedulerConcurrencyValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input ModelConcurrency
		want  ModelConcurrency
		bad   bool
	}{
		{"defaults", ModelConcurrency{}, ModelConcurrency{8, 2, 4}, false},
		{"small total defaults", ModelConcurrency{Total: 1}, ModelConcurrency{1, 1, 1}, false},
		{"explicit", ModelConcurrency{128, 64, 32}, ModelConcurrency{128, 64, 32}, false},
		{"negative total", ModelConcurrency{Total: -1}, ModelConcurrency{}, true},
		{"negative workspace", ModelConcurrency{PerWorkspace: -1}, ModelConcurrency{}, true},
		{"negative route", ModelConcurrency{PerAuthRoute: -1}, ModelConcurrency{}, true},
		{"large total", ModelConcurrency{Total: 129}, ModelConcurrency{}, true},
		{"large workspace", ModelConcurrency{PerWorkspace: 129}, ModelConcurrency{}, true},
		{"large route", ModelConcurrency{PerAuthRoute: 129}, ModelConcurrency{}, true},
		{"workspace above total", ModelConcurrency{Total: 2, PerWorkspace: 3}, ModelConcurrency{}, true},
		{"route above total", ModelConcurrency{Total: 2, PerAuthRoute: 3}, ModelConcurrency{}, true},
		{"workspace above default total", ModelConcurrency{PerWorkspace: 9}, ModelConcurrency{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				s, err := New(ctx, tc.input, time.Now)
				if tc.bad {
					if !errors.Is(err, runstate.ErrInvalid) || s != nil {
						t.Fatalf("invalid limits: scheduler %v, error %v", s, err)
					}
					return
				}
				if err != nil || s.Snapshot("").Limits != tc.want {
					t.Fatalf("limits: got %v, error %v; want %+v", s, err, tc.want)
				}
			})
		})
	}
}

func TestModelSchedulerRoundRobinPreventsNoisyWorkspaceStarvation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 1})
		release := modelTestAcquire(t, s, modelTestCall("a", "route"))
		waiters := make(map[string]modelTestWaiter)
		for _, workspace := range []string{"a", "a", "a", "a", "b", "b", "c"} {
			id := fmt.Sprintf("%s%d", workspace, len(waiters))
			call := modelTestCall(workspace, "route")
			call.Purpose = id
			waiters[id] = modelTestQueue(t, s, context.Background(), call)
		}
		var observed []string
		for _, id := range []string{"a0", "b4", "c6", "a1", "b5", "a2", "a3"} {
			release()
			release = modelTestGranted(t, waiters[id])
			snapshot := s.Snapshot("")
			if len(snapshot.Active) != 1 {
				t.Fatalf("active calls: %+v", snapshot.Active)
			}
			observed = append(observed, snapshot.Active[0].Purpose)
		}
		release()
		if !slices.Equal(observed, []string{"a0", "b4", "c6", "a1", "b5", "a2", "a3"}) {
			t.Fatalf("dispatch order: %v", observed)
		}
		if snapshot := s.Snapshot(""); len(snapshot.Active)+len(snapshot.Waiting) != 0 {
			t.Fatalf("completed calls remain: %+v", snapshot)
		}
	})
}

func TestModelSchedulerIndependentRouteBypassesSlowRouteInSameWorkspace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{3, 3, 1})
		slow := modelTestAcquire(t, s, modelTestCall("a", "slow"))
		first := modelTestQueue(t, s, context.Background(), modelTestCall("a", "slow"))
		second := modelTestQueue(t, s, context.Background(), modelTestCall("a", "slow"))
		fast := modelTestAcquire(t, s, modelTestCall("a", "fast"))
		fast()
		slow()
		modelTestGranted(t, first)()
		modelTestGranted(t, second)()
	})
}

func TestModelSchedulerEnforcesAllInflightCaps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits ModelConcurrency
		next   ModelCall
		reason string
	}{
		{"global", ModelConcurrency{1, 1, 1}, modelTestCall("b", "other"), "global_limit"},
		{"workspace", ModelConcurrency{3, 1, 3}, modelTestCall("a", "other"), "workspace_limit"},
		{"auth route", ModelConcurrency{3, 3, 1}, modelTestCall("b", "same"), "auth_route_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := modelTestScheduler(t, tc.limits)
				release := modelTestAcquire(t, s, modelTestCall("a", "same"))
				waiter := modelTestQueue(t, s, context.Background(), tc.next)
				snapshot := s.Snapshot("")
				if len(snapshot.Active) != 1 || len(snapshot.Waiting) != 1 ||
					snapshot.Waiting[0].Reason != tc.reason {
					t.Fatalf("cap not enforced: %+v", snapshot)
				}
				release()
				next := modelTestGranted(t, waiter)
				release()
				if snapshot := s.Snapshot(""); len(snapshot.Active) != 1 {
					t.Fatalf("duplicate release changed active slots: %+v", snapshot)
				}
				next()
			})
		})
	}
}
