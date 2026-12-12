package scheduling

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/runstate"
)

func TestModelSchedulerCancelledAndDeadlineWaitsNeverDispatch(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "cancelled"
		if deadline {
			name = "deadline"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := modelTestScheduler(t, ModelConcurrency{Total: 1})
				release := modelTestAcquire(t, s, modelTestCall("holder", "route"))
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				waiter := modelTestQueue(t, s, ctx, modelTestCall("waiting", "route"))
				want := context.Canceled
				if deadline {
					<-ctx.Done()
					want = context.DeadlineExceeded
				} else {
					cancel()
				}
				result := modelTestReceive(t, waiter.result)
				if !errors.Is(result.err, want) || result.release != nil {
					t.Fatalf("failed wait: %+v, want %v", result, want)
				}
				if note := modelTestReceive(t, waiter.notes); note.State != "cancelled" {
					t.Fatalf("failed wait event: %+v", note)
				}
				if snapshot := s.Snapshot(""); len(snapshot.Waiting) != 0 || len(snapshot.Active) != 1 {
					t.Fatalf("cancel changed holder or retained waiter: %+v", snapshot)
				}
				release()
				modelTestAcquire(t, s, modelTestCall("next", "route"))()
			})
		})
	}
}

func TestModelSchedulerCancellationBeforeAcquireDoesNotReserve(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		release, err := s.Acquire(ctx, modelTestCall("a", "route"), func(ModelWait) error {
			t.Error("cancelled initial acquisition emitted an event")
			return nil
		})
		if release != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled acquisition: release %t, error %v", release != nil, err)
		}
		if snapshot := s.Snapshot(""); len(snapshot.Active)+len(snapshot.Waiting) != 0 {
			t.Fatalf("cancelled acquisition reserved a slot: %+v", snapshot)
		}
	})
}

func TestModelSchedulerRechecksGrantCancellationBeforeHandoff(t *testing.T) {
	for _, cancelState := range []string{"waiting", "admitted"} {
		t.Run(cancelState, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := modelTestScheduler(t, ModelConcurrency{Total: 1})
				holder := modelTestAcquire(t, s, modelTestCall("holder", "route"))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var states []string
				release, err := s.Acquire(ctx, modelTestCall("a", "route"), func(note ModelWait) error {
					states = append(states, note.State)
					if note.State == "waiting" {
						holder()
					}
					if note.State == cancelState {
						cancel()
					}
					return nil
				})
				want := []string{"waiting", "cancelled"}
				if cancelState == "admitted" {
					want = []string{"waiting", "admitted", "cancelled"}
				}
				if release != nil || !errors.Is(err, context.Canceled) || !slices.Equal(states, want) {
					t.Fatalf("grant cancellation: release %t, error %v, states %v", release != nil, err, states)
				}
				modelTestAcquire(t, s, modelTestCall("next", "route"))()
			})
		})
	}
}

func TestModelSchedulerCancellationRemovesSlotWhileCallbackIsBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 1})
		holder := modelTestAcquire(t, s, modelTestCall("holder", "route"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		entered, unblock := make(chan struct{}), make(chan struct{})
		result := make(chan modelTestResult, 1)
		go func() {
			release, err := s.Acquire(ctx, modelTestCall("waiting", "route"), func(note ModelWait) error {
				if note.State == "waiting" {
					close(entered)
					<-unblock
				}
				return nil
			})
			result <- modelTestResult{release, err}
		}()
		modelTestReceive(t, entered)
		holder()
		cancel()
		synctest.Wait()
		if snapshot := s.Snapshot(""); len(snapshot.Active)+len(snapshot.Waiting) != 0 {
			t.Fatalf("blocked callback retained a cancelled reservation: %+v", snapshot)
		}
		modelTestAcquire(t, s, modelTestCall("other", "route"))()
		close(unblock)
		if got := modelTestReceive(t, result); !errors.Is(got.err, context.Canceled) || got.release != nil {
			t.Fatalf("blocked callback result: %+v", got)
		}
	})
}

func TestModelSchedulerRootShutdownDrainsSlotsAndRejectsNewWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root, cancel := context.WithCancel(context.Background())
		defer cancel()
		s, err := New(root, ModelConcurrency{Total: 1}, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		holder := modelTestAcquire(t, s, modelTestCall("holder", "route"))
		s.DeferRoute(modelTestCall("a", "cold"), time.Hour)
		waiter := modelTestQueue(t, s, context.Background(), modelTestCall("a", "cold"))
		cancel()
		result := modelTestReceive(t, waiter.result)
		if result.release != nil || !errors.Is(result.err, runstate.ErrClosed) {
			t.Fatalf("shutdown wait: %+v", result)
		}
		if note := modelTestReceive(t, waiter.notes); note.State != "cancelled" {
			t.Fatalf("shutdown event: %+v", note)
		}
		synctest.Wait()
		if snapshot := s.Snapshot(""); len(snapshot.Active)+len(snapshot.Waiting) != 0 {
			t.Fatalf("shutdown retained slots: %+v", snapshot)
		}
		holder()
		if release, err := s.Acquire(context.Background(), modelTestCall("new", "route"), nil); release != nil || !errors.Is(err, runstate.ErrClosed) {
			t.Fatalf("shutdown accepted work: release %t, error %v", release != nil, err)
		}
		if scheduler, err := New(root, ModelConcurrency{}, time.Now); scheduler != nil || !errors.Is(err, runstate.ErrClosed) {
			t.Fatalf("constructor accepted closed root: scheduler %v, error %v", scheduler, err)
		}
	})
}

func TestModelSchedulerCallbackFailuresReleaseAndPreserveErrors(t *testing.T) {
	for _, failState := range []string{"waiting", "admitted", "cancelled"} {
		t.Run(failState, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := modelTestScheduler(t, ModelConcurrency{Total: 1})
				holder := modelTestAcquire(t, s, modelTestCall("holder", "route"))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				callbackErr := errors.New("journal failed")
				var states []string
				release, err := s.Acquire(ctx, modelTestCall("a", "route"), func(note ModelWait) error {
					states = append(states, note.State)
					s.Snapshot("a")
					if note.State == "waiting" && failState == "admitted" {
						holder()
					}
					if note.State == "waiting" && failState == "cancelled" {
						cancel()
					}
					if note.State == failState {
						return callbackErr
					}
					return nil
				})
				if release != nil || !errors.Is(err, callbackErr) {
					t.Fatalf("callback failure: release %t, error %v", release != nil, err)
				}
				if failState == "cancelled" && !errors.Is(err, context.Canceled) {
					t.Fatalf("notification failure lost cancellation: %v", err)
				}
				want := []string{"waiting", "cancelled"}
				if failState == "admitted" {
					want = []string{"waiting", "admitted", "cancelled"}
				}
				if !slices.Equal(states, want) {
					t.Fatalf("callback order: %v, want %v", states, want)
				}
				if snapshot := s.Snapshot("a"); len(snapshot.Active)+len(snapshot.Waiting) != 0 {
					t.Fatalf("callback failure retained its call: %+v", snapshot)
				}
				holder()
				modelTestAcquire(t, s, modelTestCall("next", "route"))()
			})
		})
	}
}
