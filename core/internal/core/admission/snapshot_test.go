package admission_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestSnapshotIsFilteredDetachedAndReadOnly(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 1, QueueTotal: 2, QueuePerWorkspace: 1})
	aRelease := acquire(t, pool, admission.Owner{Workspace: "a", RequestID: "a0"})
	acquire(t, pool, admission.Owner{Workspace: "b", RequestID: "b0"})
	result := queue(t, pool, admission.Owner{Workspace: "a", RequestID: "a1"})
	first, changed := pool.Snapshot("a")
	second, again := pool.Snapshot("a")
	if changed != again || !reflect.DeepEqual(first.Active, second.Active) ||
		!reflect.DeepEqual(first.Waiting, second.Waiting) || !reflect.DeepEqual(first.Recent, second.Recent) {
		t.Fatal("Snapshot mutated pool state")
	}
	for _, entry := range append(append([]admission.Entry{}, first.Active...), first.Waiting...) {
		if entry.Workspace != "a" {
			t.Fatalf("workspace filter leaked entry: %+v", entry)
		}
	}
	for _, event := range first.Recent {
		if event.Entry.Workspace != "a" {
			t.Fatalf("workspace filter leaked event: %+v", event)
		}
	}
	if len(first.Active) != 1 || len(first.Waiting) != 1 || len(first.Recent) != 2 {
		t.Fatalf("filtered snapshot contents: %+v", first)
	}
	*first.Active[0].GrantedAt = time.Time{}
	first.Active[0].Workspace = "changed"
	first.Waiting[0].RequestID = "changed"
	for i := range first.Recent {
		if first.Recent[i].Entry.GrantedAt != nil {
			*first.Recent[i].Entry.GrantedAt = time.Time{}
		}
	}
	detached, _ := pool.Snapshot("a")
	if !reflect.DeepEqual(second.Active, detached.Active) || !reflect.DeepEqual(second.Waiting, detached.Waiting) ||
		!reflect.DeepEqual(second.Recent, detached.Recent) {
		t.Fatal("caller mutation changed pool state")
	}
	select {
	case <-changed:
		t.Fatal("Snapshot closed its own change channel")
	default:
	}
	aRelease()
	select {
	case <-changed:
	case <-bounded(t).Done():
		t.Fatal("release did not notify observers")
	}
	if got := receive(t, result); got.err != nil {
		t.Fatal(got.err)
	}
}

func TestSnapshotWaitReasonsFollowCurrentCapacity(t *testing.T) {
	for _, reason := range []string{"global_limit", "workspace_limit", "profile_busy"} {
		t.Run(reason, func(t *testing.T) {
			limits := admission.Limits{Total: 2, PerWorkspace: 1, QueueTotal: 2, QueuePerWorkspace: 2}
			holder := admission.Owner{Workspace: "a", ExclusiveKey: "profile"}
			waiter := admission.Owner{Workspace: "b", RequestID: "waiter"}
			switch reason {
			case "global_limit":
				limits.Total = 1
			case "workspace_limit":
				waiter.Workspace = "a"
			case "profile_busy":
				waiter.ExclusiveKey = "profile"
			}
			pool := poolFor(t, limits)
			release := acquire(t, pool, holder)
			result := queue(t, pool, waiter)
			snapshot, _ := pool.Snapshot("")
			if len(snapshot.Waiting) != 1 || snapshot.Waiting[0].Reason != reason {
				t.Fatalf("waiting reason = %+v, want %s", snapshot.Waiting, reason)
			}
			release()
			if got := receive(t, result); got.err != nil {
				t.Fatal(got.err)
			}
		})
	}
}

func TestSnapshotRecentEventsAreBoundedAndOrdered(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1})
	for range 140 {
		release := acquire(t, pool, admission.Owner{Workspace: "a"})
		release()
	}
	snapshot, _ := pool.Snapshot("")
	if len(snapshot.Recent) != 256 {
		t.Fatalf("recent event count = %d", len(snapshot.Recent))
	}
	for i, event := range snapshot.Recent {
		if event.Sequence != uint64(25+i) {
			t.Fatalf("event %d sequence = %d, want %d", i, event.Sequence, 25+i)
		}
		want := "acquired"
		if i%2 == 1 {
			want = "released"
		}
		if event.State != want || event.WaitMilliseconds < 0 {
			t.Fatalf("event %d = %+v", i, event)
		}
	}
}

func TestSnapshotJSONUsesPublicNamesAndOmitsExclusiveKey(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1})
	acquire(t, pool, admission.Owner{Workspace: "a", RunID: "run", RequestID: "request", ExclusiveKey: "private-profile"})
	snapshot, _ := pool.Snapshot("")
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-profile") || strings.Contains(string(raw), "Exclusive") {
		t.Fatalf("internal exclusive key leaked: %s", raw)
	}
	var wire struct {
		ObservedAt time.Time `json:"observed_at"`
		Limits     struct {
			PerWorkspace int `json:"per_workspace"`
		} `json:"limits"`
		Active []struct {
			SlotID    uint64    `json:"slot_id"`
			RunID     string    `json:"run_id"`
			RequestID string    `json:"request_id"`
			QueuedAt  time.Time `json:"queued_at"`
			GrantedAt time.Time `json:"granted_at"`
		} `json:"active"`
		Recent []struct {
			WaitMilliseconds *int64 `json:"wait_milliseconds"`
		} `json:"recent"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.ObservedAt.IsZero() || wire.Limits.PerWorkspace != 1 || len(wire.Active) != 1 ||
		wire.Active[0].SlotID != 1 || wire.Active[0].RunID != "run" || wire.Active[0].RequestID != "request" ||
		wire.Active[0].QueuedAt.IsZero() || wire.Active[0].GrantedAt.IsZero() ||
		len(wire.Recent) != 1 || wire.Recent[0].WaitMilliseconds == nil {
		t.Fatalf("snake_case wire fields missing: %s", raw)
	}
}
