package admission_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestGrantCancellationRacePreservesLeaseOwnership(t *testing.T) {
	for i := range 100 {
		pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
		release := acquire(t, pool, admission.Owner{RequestID: "first"})
		ctx, cancel := context.WithCancel(bounded(t))
		result := startAcquire(pool, ctx, admission.Owner{RequestID: "racing"})
		waitSnapshot(t, pool, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
		start := make(chan struct{})
		var workers sync.WaitGroup
		workers.Go(func() { <-start; release() })
		workers.Go(func() { <-start; cancel() })
		close(start)
		workers.Wait()
		got := receive(t, result)
		snapshot, _ := pool.Snapshot("")
		if got.err == nil {
			if got.release == nil || len(snapshot.Active) != 1 || snapshot.Active[0].RequestID != "racing" {
				t.Fatalf("iteration %d: handed-off lease disappeared: %+v", i, snapshot)
			}
			got.release()
		} else if !errors.Is(got.err, context.Canceled) || got.release != nil || len(snapshot.Active) != 0 {
			t.Fatalf("iteration %d: cancellation leaked: err=%v snapshot=%+v", i, got.err, snapshot)
		}
		pool.Close()
		if err := pool.Drain(bounded(t)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentAdmissionsNeverExceedCapsOrShareExclusiveKeys(t *testing.T) {
	limits := admission.Limits{Total: 4, PerWorkspace: 2, QueueTotal: 64, QueuePerWorkspace: 32}
	pool := poolFor(t, limits)
	ctx := bounded(t)
	start := make(chan struct{})
	results := make(chan error, 48)
	var workers sync.WaitGroup
	for i := range 48 {
		workers.Go(func() {
			<-start
			owner := admission.Owner{Workspace: fmt.Sprint(i % 3), RequestID: fmt.Sprint(i), ExclusiveKey: fmt.Sprint(i % 7)}
			release, err := pool.Acquire(ctx, owner)
			if err != nil {
				results <- err
				return
			}
			defer release()
			snapshot, _ := pool.Snapshot("")
			if len(snapshot.Active) > limits.Total {
				results <- fmt.Errorf("global active cap exceeded: %d", len(snapshot.Active))
				return
			}
			counts := make(map[string]int)
			keys := make(map[string]bool)
			for _, entry := range snapshot.Active {
				counts[entry.Workspace]++
				if counts[entry.Workspace] > limits.PerWorkspace || keys[entry.ExclusiveKey] {
					results <- fmt.Errorf("workspace cap or exclusive key violated: %+v", snapshot.Active)
					return
				}
				keys[entry.ExclusiveKey] = true
			}
			results <- nil
		})
	}
	close(start)
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	pool.Close()
	if err := pool.Drain(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCloseGrantRaceLeavesOnlyReturnedLeases(t *testing.T) {
	for range 100 {
		pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
		release := acquire(t, pool, admission.Owner{})
		result := queue(t, pool, admission.Owner{RequestID: "racing"})
		start := make(chan struct{})
		var workers sync.WaitGroup
		workers.Go(func() { <-start; release() })
		workers.Go(func() { <-start; pool.Close() })
		close(start)
		workers.Wait()
		got := receive(t, result)
		snapshot, _ := pool.Snapshot("")
		if got.err == nil {
			if len(snapshot.Active) != 1 {
				t.Fatalf("Close revoked returned lease: %+v", snapshot)
			}
			got.release()
		} else if !errors.Is(got.err, admission.ErrClosed) || got.release != nil || len(snapshot.Active) != 0 {
			t.Fatalf("Close left unreturned lease: err=%v snapshot=%+v", got.err, snapshot)
		}
		if err := pool.Drain(bounded(t)); err != nil {
			t.Fatal(err)
		}
	}
}
