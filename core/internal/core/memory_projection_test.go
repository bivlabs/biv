package core_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryProjectionIsStableAcrossUnrelatedWritesAndBounded(t *testing.T) {
	var calls atomic.Int32
	systems := make(chan string, 2)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		systems <- in.System
		return provider.Turn{Text: "done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	origin := memory.Origin{Kind: "operator"}
	seed := memory.Change{Key: memory.Key{Scope: "user", ID: "stable"}, RequestID: "stable", Content: "stable-sentinel"}
	if _, err := engine.Memory.Apply(t.Context(), seed, origin); err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.MemoryScope = "user"
	var projections []*core.MemoryProjection
	for index := range 2 {
		input.RequestID = fmt.Sprintf("stable-%d", index)
		run, err := engine.Submit(t.Context(), input)
		if err != nil || completed(t, engine, run.ID).State != core.Completed {
			t.Fatal("projection run failed", err)
		}
		event := runEvent(t, engine, run.ID, func(event core.Event) bool { return event.Memory != nil })
		projections = append(projections, event.Memory)
		if index == 0 {
			other := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: t.TempDir(), ID: "unrelated"},
				RequestID: "unrelated", Content: "must-not-change-user-prefix"}
			if _, err := engine.Memory.Apply(t.Context(), other, origin); err != nil {
				t.Fatal(err)
			}
		}
	}
	if <-systems != <-systems || projections[0].SHA256 != projections[1].SHA256 ||
		projections[0].Revision == projections[1].Revision {
		t.Fatal("unrelated ledger update invalidated the pinned prefix or lost audit revision")
	}
	large := memory.Change{Key: memory.Key{Scope: "user", ID: "large"}, RequestID: "large",
		Content: strings.Repeat("x", memory.MaxContent)}
	if _, err := engine.Memory.Apply(t.Context(), large, origin); err != nil {
		t.Fatal(err)
	}
	input.RequestID = "oversized"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed || calls.Load() != 2 {
		t.Fatalf("oversized projection reached the provider or was silently omitted: %+v", final)
	}
}
