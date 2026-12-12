package admission_test

import (
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func limitsName(limits admission.Limits) string {
	return fmt.Sprintf("%d_%d_%d_%d", limits.Total, limits.PerWorkspace, limits.QueueTotal, limits.QueuePerWorkspace)
}

func TestWaitingWorkspacesReceiveRoundRobinGrants(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 8, QueuePerWorkspace: 3})
	release := acquire(t, pool, admission.Owner{Workspace: "holder"})
	results := make(map[string]<-chan acquisition)
	for _, id := range []string{"a1", "a2", "b1", "b2", "c1"} {
		results[id] = queue(t, pool, admission.Owner{Workspace: id[:1], RequestID: id})
	}
	for _, id := range []string{"a1", "b1", "c1", "a2", "b2"} {
		release()
		got := receive(t, results[id])
		if got.err != nil {
			t.Fatalf("grant %s: %v", id, got.err)
		}
		release = got.release
	}
}

func TestInteractivePreferenceAllowsAtMostThreeBackgroundBypasses(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 12, QueuePerWorkspace: 12})
	release := acquire(t, pool, admission.Owner{Workspace: "w"})
	results := make(map[string]<-chan acquisition)
	for _, id := range []string{"b1", "b2", "i1", "i2", "i3", "i4", "i5", "i6", "i7"} {
		results[id] = queue(t, pool, admission.Owner{Workspace: "w", RequestID: id, Interactive: id[0] == 'i'})
	}
	for _, id := range []string{"i1", "i2", "i3", "b1", "i4", "i5", "i6", "b2", "i7"} {
		release()
		got := receive(t, results[id])
		if got.err != nil {
			t.Fatalf("grant %s: %v", id, got.err)
		}
		release = got.release
	}
}

func TestOccupiedKeyDoesNotBlockEligibleEntries(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 2, QueueTotal: 8, QueuePerWorkspace: 8})
	keyRelease := acquire(t, pool, admission.Owner{Workspace: "holder", ExclusiveKey: "profile"})
	capRelease := acquire(t, pool, admission.Owner{Workspace: "holder"})
	blocked := queue(t, pool, admission.Owner{Workspace: "a", RequestID: "blocked", ExclusiveKey: "profile"})
	free := queue(t, pool, admission.Owner{Workspace: "a", RequestID: "free"})
	capRelease()
	got := receive(t, free)
	if got.err != nil {
		t.Fatalf("eligible entry behind occupied key: %v", got.err)
	}
	snapshot, _ := pool.Snapshot("a")
	if len(snapshot.Waiting) != 1 || snapshot.Waiting[0].RequestID != "blocked" {
		t.Fatalf("exclusive-key waiter lost: %+v", snapshot.Waiting)
	}
	keyRelease()
	if got := receive(t, blocked); got.err != nil {
		t.Fatalf("key was not released: %v", got.err)
	}
}

func TestBlockedWorkspaceDoesNotPreventOtherWorkspaceGrant(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 1, QueueTotal: 4, QueuePerWorkspace: 2})
	aRelease := acquire(t, pool, admission.Owner{Workspace: "a"})
	bRelease := acquire(t, pool, admission.Owner{Workspace: "b"})
	a := queue(t, pool, admission.Owner{Workspace: "a", RequestID: "a1"})
	c := queue(t, pool, admission.Owner{Workspace: "c", RequestID: "c1"})
	bRelease()
	if got := receive(t, c); got.err != nil {
		t.Fatalf("eligible workspace blocked: %v", got.err)
	}
	aRelease()
	if got := receive(t, a); got.err != nil {
		t.Fatalf("workspace did not resume: %v", got.err)
	}
}

func TestBlockedBackgroundDoesNotConsumeInteractiveBudget(t *testing.T) {
	pool := poolFor(t, admission.Limits{Total: 2, PerWorkspace: 2, QueueTotal: 8, QueuePerWorkspace: 8})
	keyRelease := acquire(t, pool, admission.Owner{Workspace: "holder", ExclusiveKey: "profile"})
	release := acquire(t, pool, admission.Owner{Workspace: "holder"})
	background := queue(t, pool, admission.Owner{Workspace: "a", RequestID: "bg", ExclusiveKey: "profile"})
	for i := range 5 {
		interactive := queue(t, pool, admission.Owner{Workspace: "a", RequestID: fmt.Sprint(i), Interactive: true})
		release()
		got := receive(t, interactive)
		if got.err != nil {
			t.Fatalf("interactive grant with ineligible background: %v", got.err)
		}
		release = got.release
	}
	keyRelease()
	if got := receive(t, background); got.err != nil {
		t.Fatalf("background after key release: %v", got.err)
	}
}
