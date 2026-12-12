package scheduling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestModelSchedulerQueueBoundsPermitUnrelatedRunnableCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 2})
		cold := modelTestCall("a", "cold")
		s.DeferRoute(cold, time.Hour)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var waiters []modelTestWaiter
		for workspace := range 4 {
			call := cold
			call.Workspace = fmt.Sprintf("workspace-%d", workspace)
			for range 64 {
				waiters = append(waiters, modelTestQueue(t, s, ctx, call))
			}
			if release, err := s.Acquire(ctx, call, nil); release != nil || !errors.Is(err, ErrModelQueueFull) {
				t.Fatalf("workspace overflow: release %t, error %v", release != nil, err)
			}
		}
		overflow := cold
		overflow.Workspace = "new-workspace"
		if release, err := s.Acquire(ctx, overflow, nil); release != nil || !errors.Is(err, ErrModelQueueFull) {
			t.Fatalf("global overflow: release %t, error %v", release != nil, err)
		}
		if snapshot := s.Snapshot(""); len(snapshot.Waiting) != 256 {
			t.Fatalf("global queue size %d, want 256", len(snapshot.Waiting))
		}
		modelTestAcquire(t, s, modelTestCall("workspace-0", "warm"))()
		cancel()
		for _, waiter := range waiters {
			if result := modelTestReceive(t, waiter.result); !errors.Is(result.err, context.Canceled) || result.release != nil {
				t.Fatalf("queue cleanup: %+v", result)
			}
		}
		if snapshot := s.Snapshot(""); len(snapshot.Waiting) != 0 {
			t.Fatalf("cancelled queues remain: %d", len(snapshot.Waiting))
		}
	})
}

func TestModelSchedulerSnapshotFiltersExactWorkspaceAndCopiesMetadata(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{3, 1, 3})
		a := modelTestAcquire(t, s, modelTestCall("a", "route"))
		child := modelTestAcquire(t, s, modelTestCall("a/child", "route"))
		empty := modelTestAcquire(t, s, modelTestCall("", "route"))
		waiter := modelTestQueue(t, s, context.Background(), modelTestCall("a", "route"))
		snapshot := s.Snapshot("a")
		if len(snapshot.Active) != 1 || len(snapshot.Waiting) != 1 ||
			snapshot.Active[0].Workspace != "a" || snapshot.Waiting[0].Workspace != "a" {
			t.Fatalf("workspace snapshot: %+v", snapshot)
		}
		if all := s.Snapshot(""); len(all.Active) != 3 || len(all.Waiting) != 1 {
			t.Fatalf("operator snapshot: %+v", all)
		}
		if absent := s.Snapshot("a-prefix"); len(absent.Active)+len(absent.Waiting) != 0 {
			t.Fatalf("non-exact workspace matched: %+v", absent)
		}
		snapshot.Active[0].Purpose = "mutated"
		snapshot.Waiting[0].Workspace = "mutated"
		if actual := s.Snapshot("a"); actual.Active[0].Purpose != "generation" || actual.Waiting[0].Workspace != "a" {
			t.Fatalf("snapshot aliases live metadata: %+v", actual)
		}
		encoded, err := json.Marshal(s.Snapshot("a"))
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"observed_at"`, `"limits"`, `"per_workspace"`, `"per_auth_route"`, `"slot_id"`, `"queued_at"`, `"binding_id"`} {
			if !strings.Contains(string(encoded), field) {
				t.Errorf("snapshot JSON missing %s: %s", field, encoded)
			}
		}
		if strings.Contains(string(encoded), "a/child") {
			t.Fatalf("filtered JSON leaked another workspace: %s", encoded)
		}
		a()
		modelTestGranted(t, waiter)()
		child()
		empty()
	})
}

func TestModelSchedulerReleaseIsIdempotentUnderConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{Total: 1})
		release := modelTestAcquire(t, s, modelTestCall("a", "route"))
		next := modelTestQueue(t, s, context.Background(), modelTestCall("b", "route"))
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(release)
		}
		wg.Wait()
		nextRelease := modelTestGranted(t, next)
		if snapshot := s.Snapshot(""); len(snapshot.Active) != 1 || snapshot.Active[0].Workspace != "b" {
			t.Fatalf("concurrent releases damaged the next reservation: %+v", snapshot)
		}
		nextRelease()
		modelTestAcquire(t, s, modelTestCall("c", "route"))()
	})
}

func TestModelSchedulerConfiguredCapsAllowMultipleSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := modelTestScheduler(t, ModelConcurrency{3, 2, 2})
		first := modelTestAcquire(t, s, modelTestCall("a", "shared"))
		second := modelTestAcquire(t, s, modelTestCall("a", "shared"))
		workspace := modelTestQueue(t, s, context.Background(), modelTestCall("a", "other"))
		route := modelTestQueue(t, s, context.Background(), modelTestCall("b", "shared"))
		third := modelTestAcquire(t, s, modelTestCall("c", "other"))
		if snapshot := s.Snapshot(""); len(snapshot.Active) != 3 || len(snapshot.Waiting) != 2 {
			t.Fatalf("configured capacities: %+v", snapshot)
		}
		first()
		modelTestGranted(t, workspace)()
		modelTestGranted(t, route)()
		second()
		third()
	})
}
