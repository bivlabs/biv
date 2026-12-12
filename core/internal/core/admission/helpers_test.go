package admission_test

import (
	"context"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type acquisition struct {
	release func()
	err     error
}

func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func poolFor(t *testing.T, limits admission.Limits) *admission.Pool {
	t.Helper()
	pool := admission.New(limits)
	t.Cleanup(pool.Close)
	return pool
}

func acquire(t *testing.T, pool *admission.Pool, owner admission.Owner) func() {
	t.Helper()
	release, err := pool.Acquire(bounded(t), owner)
	if err != nil {
		t.Fatalf("Acquire(%+v): %v", owner, err)
	}
	t.Cleanup(release)
	return release
}

func startAcquire(pool *admission.Pool, ctx context.Context, owner admission.Owner) <-chan acquisition {
	result := make(chan acquisition, 1)
	go func() {
		release, err := pool.Acquire(ctx, owner)
		result <- acquisition{release: release, err: err}
	}()
	return result
}

func receive(t *testing.T, result <-chan acquisition) acquisition {
	t.Helper()
	select {
	case got := <-result:
		if got.release != nil {
			t.Cleanup(got.release)
		}
		return got
	case <-bounded(t).Done():
		t.Fatal("acquisition did not finish")
		return acquisition{}
	}
}

func waitSnapshot(t *testing.T, pool *admission.Pool, ready func(admission.Snapshot) bool) admission.Snapshot {
	t.Helper()
	ctx := bounded(t)
	for {
		snapshot, changed := pool.Snapshot("")
		if ready(snapshot) {
			return snapshot
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("snapshot condition not met: active=%+v waiting=%+v", snapshot.Active, snapshot.Waiting)
		}
	}
}

func queue(t *testing.T, pool *admission.Pool, owner admission.Owner) <-chan acquisition {
	t.Helper()
	result := startAcquire(pool, bounded(t), owner)
	waitSnapshot(t, pool, func(snapshot admission.Snapshot) bool {
		for _, entry := range snapshot.Waiting {
			if entry.RequestID == owner.RequestID {
				return true
			}
		}
		return false
	})
	return result
}
