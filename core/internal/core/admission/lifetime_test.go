package admission_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestQueuedCancellationReclaimsQueueCapacity(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	release := acquire(t, pool, admission.Owner{})
	ctx, cancel := context.WithCancel(bounded(t))
	defer cancel()
	cancelled := startAcquire(pool, ctx, admission.Owner{RequestID: "cancel"})
	waitSnapshot(t, pool, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
	cancel()
	if got := receive(t, cancelled); got.release != nil || !errors.Is(got.err, context.Canceled) {
		t.Fatalf("cancelled queue entry = (%v, %v)", got.release != nil, got.err)
	}
	next := queue(t, pool, admission.Owner{RequestID: "next"})
	release()
	if got := receive(t, next); got.err != nil {
		t.Fatalf("reclaimed queue entry: %v", got.err)
	}
}

func TestHandedOffLeaseSurvivesCancellationAndCloseUntilOwnerCleanup(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	ctx, cancel := context.WithCancel(bounded(t))
	defer cancel()
	release, err := pool.Acquire(ctx, admission.Owner{RequestID: "owned"})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	queued := queue(t, pool, admission.Owner{RequestID: "queued"})
	cancel()
	pool.Close()
	pool.Close()
	if got := receive(t, queued); got.release != nil || !errors.Is(got.err, admission.ErrClosed) {
		t.Fatalf("Close queued result = (%v, %v)", got.release != nil, got.err)
	}
	snapshot, _ := pool.Snapshot("")
	if len(snapshot.Active) != 1 || snapshot.Active[0].RequestID != "owned" || len(snapshot.Waiting) != 0 {
		t.Fatalf("Close revoked handed-off lease: %+v", snapshot)
	}
	cancelled, stop := context.WithCancel(bounded(t))
	stop()
	if err := pool.Drain(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Drain returned before cleanup: %v", err)
	}
	release()
	if err := pool.Drain(bounded(t)); err != nil {
		t.Fatalf("Drain after cleanup: %v", err)
	}
	if release, err := pool.Acquire(bounded(t), admission.Owner{}); release != nil || !errors.Is(err, admission.ErrClosed) {
		t.Fatalf("Acquire after Close = (%v, %v)", release != nil, err)
	}
}

type handoffContext struct {
	context.Context
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (ctx *handoffContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.entered) })
	<-ctx.resume
	return ctx.Context.Done()
}

func TestUnreturnedReservationIsReclaimedBeforeHandoff(t *testing.T) {
	for _, action := range []string{"cancel", "close"} {
		t.Run(action, func(t *testing.T) {
			pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1})
			ctx, cancel := context.WithCancel(bounded(t))
			defer cancel()
			gated := &handoffContext{Context: ctx, entered: make(chan struct{}), resume: make(chan struct{})}
			resume := sync.OnceFunc(func() { close(gated.resume) })
			defer resume()
			result := startAcquire(pool, gated, admission.Owner{ExclusiveKey: "key"})
			select {
			case <-gated.entered:
			case <-bounded(t).Done():
				t.Fatal("reservation was not made")
			}
			want := context.Canceled
			if action == "close" {
				pool.Close()
				want = admission.ErrClosed
			} else {
				cancel()
			}
			resume()
			got := receive(t, result)
			if got.release != nil || !errors.Is(got.err, want) {
				t.Fatalf("unreturned grant = (%v, %v), want %v", got.release != nil, got.err, want)
			}
			if err := pool.Drain(bounded(t)); err != nil {
				t.Fatalf("reservation leaked: %v", err)
			}
			if action == "cancel" {
				acquire(t, pool, admission.Owner{ExclusiveKey: "key"})
			}
		})
	}
}

func TestConcurrentReleaseIsIdempotent(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 2, QueuePerWorkspace: 2})
	release := acquire(t, pool, admission.Owner{RequestID: "first"})
	next := queue(t, pool, admission.Owner{RequestID: "next"})
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(release)
	}
	workers.Wait()
	got := receive(t, next)
	if got.err != nil {
		t.Fatal(got.err)
	}
	snapshot, _ := pool.Snapshot("")
	released := 0
	for _, event := range snapshot.Recent {
		if event.State == "released" && event.Entry.RequestID == "first" {
			released++
		}
	}
	if released != 1 || len(snapshot.Active) != 1 || snapshot.Active[0].RequestID != "next" {
		t.Fatalf("release was not idempotent: released=%d active=%+v", released, snapshot.Active)
	}
}
