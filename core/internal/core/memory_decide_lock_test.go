package core_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func decideWithin(t *testing.T, engine *core.Engine, run core.RunID, access core.MemoryAccess) core.MemoryDecision {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type result struct {
		decision core.MemoryDecision
		err      error
	}
	done := make(chan result, 1)
	go func() {
		decision, err := engine.DecideMemory(ctx, core.MemoryDecisionRequest{RunID: run}, access)
		done <- result{decision, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.decision
	case <-ctx.Done():
		t.Fatalf("DecideMemory did not return: %v", ctx.Err())
	}
	return core.MemoryDecision{}
}

func TestMemoryControlWinsWhileAdoptionAuthorizesOutsideTheEngineLock(t *testing.T) {
	f := newRecordFixture(t)
	id, event := f.owner(t, "An adoption can still be pending.")
	source, _, _ := f.engine.Status(id)
	extraction := f.extraction(t, proposed("add", "fact", "fact-pending", "workspace", "observed",
		"An adoption can still be pending.", memory.ExtractionSource{RunID: string(id), Sequence: event.Sequence}))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	type result struct {
		decision core.MemoryDecision
		err      error
	}
	done := make(chan result, 1)
	go func() {
		decision, err := f.engine.DecideMemory(ctx, core.MemoryDecisionRequest{RunID: extraction},
			core.MemoryAccess{Source: func(memory.Source) bool {
				once.Do(func() { close(entered) })
				select {
				case <-release:
					return true
				case <-ctx.Done():
					return false
				}
			}})
		done <- result{decision, err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("adoption did not reach its authorization callback")
	}
	setMemoryMode(t, f.engine, source, memory.MemoryOff)
	close(release)
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatal(out.err)
		}
		expectStatus(t, out.decision.Items, "rejected", "source_excluded")
	case <-ctx.Done():
		t.Fatal("control/adoption deadlocked")
	}
	if _, err := f.engine.ReadMemory(ctx, memory.Key{Scope: "workspace", Workspace: f.workspace, ID: "fact-pending"}); err == nil {
		t.Fatal("a late authorized candidate was persisted")
	}
}

func TestMemoryDecisionAccessMayCallBackIntoTheEngine(t *testing.T) {
	f := newRecordFixture(t)
	source, event := f.said(t, "The build uses Go modules.", nil)
	cite := memory.ExtractionSource{RunID: string(source), Sequence: event.Sequence}
	readable := func(run string) bool {
		_, _, err := f.engine.Status(core.RunID(run))
		return err == nil
	}
	var asked []memory.Source
	access := core.MemoryAccess{
		Key: func(memory.Key) bool { return readable(string(source)) },
		Source: func(s memory.Source) bool {
			asked = append(asked, s)
			return readable(s.RunID)
		},
	}
	add := func(name string) memory.ExtractionChange {
		return proposed("add", "fact", name, "workspace", "observed", "The build uses Go modules.", cite)
	}
	item := expectStatus(t, decideWithin(t, f.engine, f.extraction(t, add("fact-build-modules")), access).Items, "adopted", "")
	if item.Entry.Metadata.Sources[0].RunID != string(source) {
		t.Fatalf("adopted sources: %+v", item.Entry.Metadata.Sources)
	}
	if !slices.ContainsFunc(asked, func(s memory.Source) bool {
		return s.RunID == string(source) && s.Sequence == event.Sequence && s.Workspace == f.workspace && s.SHA256 != ""
	}) {
		t.Fatalf("the source was not authorized with its engine-filled workspace and digest: %+v", asked)
	}

	denySource := access
	denySource.Source = func(s memory.Source) bool { return readable(s.RunID) && s.RunID != string(source) }
	expectStatus(t, decideWithin(t, f.engine, f.extraction(t, add("fact-build-tool")), denySource).Items, "rejected", "source_not_granted")
	denyKey := access
	denyKey.Key = func(memory.Key) bool { return !readable(string(source)) }
	expectStatus(t, decideWithin(t, f.engine, f.extraction(t, add("fact-build-cache")), denyKey).Items, "rejected", "scope_not_granted")
}

func TestPresumptionAccumulatedEvidenceIsAuthorizedWithoutTheEngineLock(t *testing.T) {
	f := newBundleFixture(t)
	first, _, held := f.heldTables(t)
	second, event := f.ownerIn(t, "", "이번에도 표가 낫다")
	revise := presume("preference-tables", "preference", held.Revision, pointAt(second.ID, event, "표가 낫다"))
	readable := func(run string) bool {
		if run != string(first.ID) {
			return true
		}
		_, _, err := f.engine.Status(first.ID)
		return err == nil
	}
	deny := core.MemoryAccess{Source: func(s memory.Source) bool { return readable(s.RunID) && s.RunID != string(first.ID) }}
	expectStatus(t, decideWithin(t, f.engine, f.extraction(t, revise), deny).Items, "rejected", "source_not_granted")

	var asked []string
	allow := core.MemoryAccess{Source: func(s memory.Source) bool {
		asked = append(asked, s.RunID)
		return readable(s.RunID)
	}}
	item := expectStatus(t, decideWithin(t, f.engine, f.extraction(t, revise), allow).Items, "adopted", "")
	if !slices.Contains(asked, string(first.ID)) || !slices.Contains(asked, string(second.ID)) {
		t.Fatalf("authorized runs %v, want %s and %s", asked, first.ID, second.ID)
	}
	if p := item.Entry.Metadata.Presumption; p == nil || p.ConfirmedIn != string(second.SessionID) {
		t.Fatalf("accumulated evidence did not confirm: %+v", item.Entry.Metadata)
	}
}
