package admission_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestNewRejectsInvalidLimits(t *testing.T) {
	for _, limits := range []admission.Limits{
		{}, {Total: -1, PerWorkspace: 1}, {Total: 1, PerWorkspace: 0},
		{Total: 1, PerWorkspace: 2}, {Total: 1, PerWorkspace: 1, QueueTotal: -1},
		{Total: 1, PerWorkspace: 1, QueuePerWorkspace: -1},
		{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 2},
	} {
		t.Run(limitsName(limits), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("New(%+v) did not panic", limits)
				}
			}()
			admission.New(limits)
		})
	}
}

func TestImmediateAdmissionEnforcesActiveCaps(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 1})
	a := acquire(t, pool, admission.Owner{Workspace: "a"})
	for _, workspace := range []string{"a", "b", "c"} {
		release, err := pool.Acquire(bounded(t), admission.Owner{Workspace: workspace})
		if workspace == "b" {
			if err != nil {
				t.Fatalf("second workspace denied: %v", err)
			}
			t.Cleanup(release)
		} else if !errors.Is(err, admission.ErrQueueFull) || release != nil {
			t.Fatalf("capacity rejection for %q = (%v, %v)", workspace, release != nil, err)
		}
	}
	a()
	acquire(t, pool, admission.Owner{Workspace: "c"})
}

func TestQueueCapsCountPendingAdmissionsOnly(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 1, QueueTotal: 2, QueuePerWorkspace: 1})
	acquire(t, pool, admission.Owner{Workspace: "a"})
	acquire(t, pool, admission.Owner{Workspace: "b"})
	a := queue(t, pool, admission.Owner{Workspace: "a", RequestID: "a1"})
	if release, err := pool.Acquire(bounded(t), admission.Owner{Workspace: "a"}); release != nil || !errors.Is(err, admission.ErrQueueFull) {
		t.Fatalf("workspace queue cap = (%v, %v)", release != nil, err)
	}
	b := queue(t, pool, admission.Owner{Workspace: "b", RequestID: "b1"})
	if release, err := pool.Acquire(bounded(t), admission.Owner{Workspace: "c"}); release != nil || !errors.Is(err, admission.ErrQueueFull) {
		t.Fatalf("global queue cap = (%v, %v)", release != nil, err)
	}
	pool.Close()
	for _, result := range []<-chan acquisition{a, b} {
		if got := receive(t, result); !errors.Is(got.err, admission.ErrClosed) {
			t.Fatalf("queued acquisition after Close: %v", got.err)
		}
	}
}

func TestZeroWorkspaceQueueCapDisablesWaiting(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 2})
	acquire(t, pool, admission.Owner{})
	release, err := pool.Acquire(bounded(t), admission.Owner{Workspace: "other"})
	if release != nil || !errors.Is(err, admission.ErrQueueFull) {
		t.Fatalf("zero workspace queue cap = (%v, %v)", release != nil, err)
	}
}

func TestEmptyWorkspaceIsOneCallerBucket(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 1})
	acquire(t, pool, admission.Owner{RunID: "one"})
	release, err := pool.Acquire(bounded(t), admission.Owner{RunID: "two"})
	if release != nil || !errors.Is(err, admission.ErrQueueFull) {
		t.Fatalf("unscoped bucket cap = (%v, %v)", release != nil, err)
	}
	acquire(t, pool, admission.Owner{Workspace: "named"})
}

func TestAcquireChecksCancellationBeforeClosureAndCapacity(t *testing.T) {
	for _, closed := range []bool{false, true} {
		pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1})
		acquire(t, pool, admission.Owner{})
		if closed {
			pool.Close()
		}
		ctx, cancel := context.WithCancel(bounded(t))
		cancel()
		release, err := pool.Acquire(ctx, admission.Owner{})
		if release != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("closed=%v: cancelled Acquire = (%v, %v)", closed, release != nil, err)
		}
	}
}
