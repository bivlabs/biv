package memory_test

import (
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestSettleCountsThePresumptionsItSwitches(t *testing.T) {
	memory.WithSQLLog(t, checkSettleCountsThePresumptionsItSwitches)
}

func checkSettleCountsThePresumptionsItSwitches(t *testing.T, backend *memory.TestLog) {
	ctx, owner := t.Context(), memory.Origin{Kind: "owner"}
	open := func() *memory.Store {
		store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return store
	}
	store := open()
	applyPresumption(t, store)
	mark, _, switched, err := store.ApplyForget(ctx, forgetMark(firstSaid, "forget-01", true, 0), owner, twoSessions)
	if err != nil || switched != 1 {
		t.Fatalf("forget switched %d: %v", switched, err)
	}
	if _, switched, err = store.SettlePresumptions(ctx, "forget-01", owner, twoSessions); err != nil || switched != 0 {
		t.Fatalf("settling again switched %d: %v", switched, err)
	}
	if _, _, switched, err = store.ApplyForget(ctx, forgetMark(firstSaid, "lift-01", false, mark.Revision), owner, twoSessions); err != nil || switched != 1 {
		t.Fatalf("lift switched %d: %v", switched, err)
	}

	store = open()
	presumed, err := store.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "preference-tables"}, RequestID: "extract-0",
		Content: "The owner prefers tables.", Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference",
			UID: "m-bbbbbbbbbbbbbbbbbbbb", Kind: "inferred", State: "active", Reason: "Seen in three sessions",
			Presumption: &memory.Presumption{Sessions: []string{"S1", "S2", "S3"}, ConfirmedIn: "S2"},
			Sources:     []memory.Source{firstSaid, secondSaid, thirdSaid}}}, policyOrigin)
	if err != nil || !presumed.Metadata.Presumed() {
		t.Fatalf("presumption: %+v %v", presumed, err)
	}
	_, settled, switched, err := store.ApplyForget(ctx, forgetMark(firstSaid, "forget-01", true, 0), owner, threeSessions)
	if err != nil || len(settled) != 1 || !settled[0].Metadata.Presumed() || switched != 0 {
		t.Fatalf("forget of one of three settled %+v and switched %d: %v", settled, switched, err)
	}
}
