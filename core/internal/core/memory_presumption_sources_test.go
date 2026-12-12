package core_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

type presumedTables struct {
	key           memory.Key
	revision      uint64
	first, second memory.ExtractionSource
}

func (f *bundleFixture) presumedTables(t *testing.T) presumedTables {
	t.Helper()
	_, first, held := f.heldTables(t)
	run, event := f.ownerIn(t, "", "이번에도 표가 낫다")
	second := pointAt(run.ID, event, "표가 낫다")
	item := expectStatus(t, f.decision(t, presume("preference-tables", "preference", held.Revision, first, second)).Items, "adopted", "")
	return presumedTables{key: item.Entry.Key, revision: item.Entry.Revision, first: first, second: second}
}

func (f *bundleFixture) withThird(t *testing.T, p presumedTables) (memory.ExtractionSource, uint64) {
	t.Helper()
	run, event := f.ownerIn(t, "", "역시 표가 최고야")
	third := pointAt(run.ID, event, "표가 최고야")
	item := expectStatus(t, f.decision(t, presume("preference-tables", "preference", p.revision, p.first, p.second, third)).Items, "adopted", "")
	return third, item.Entry.Revision
}

func (f *bundleFixture) forgetSpan(t *testing.T, requestID string, span memory.ExtractionSource) core.ForgetResult {
	t.Helper()
	result, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: memory.Key{Scope: "workspace", Workspace: f.workspace},
		RequestID: requestID, Source: &core.ForgetSource{RunID: core.RunID(span.RunID), Sequence: span.Sequence, Start: span.Start, End: span.End}})
	if err != nil || result.Entry.Metadata.Type != memory.MarkType {
		t.Fatalf("forget %s: %+v %v", requestID, result.Entry, err)
	}
	return result
}

func (f *bundleFixture) restore(t *testing.T, requestID string, entry memory.Entry) core.ForgetResult {
	t.Helper()
	result, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: entry.Key, RequestID: requestID,
		ExpectedRevision: entry.Revision, Restore: true})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *bundleFixture) eraseRecords(t *testing.T, requestID string, keys ...memory.Key) (core.EraseScope, core.EraseReceipt) {
	t.Helper()
	scope, err := f.engine.EraseScope(t.Context(), core.EraseRequest{Records: keys})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := f.engine.Erase(t.Context(), core.EraseRequest{Records: keys, Token: scope.Token, RequestID: requestID,
		OwnerInput: &core.OwnerInput{}})
	if err != nil {
		t.Fatal(err)
	}
	return scope, receipt
}

func (f *bundleFixture) explicitAt(t *testing.T, name string, span memory.ExtractionSource) memory.Entry {
	t.Helper()
	return *expectStatus(t, f.decide(t, proposed("add", "decision", name, "workspace", "explicit", "Answers use tables.", span)), "adopted", "").Entry
}

func (f *bundleFixture) settled(t *testing.T, key memory.Key, state string, sessions, live, aside int) memory.Entry {
	t.Helper()
	entry, err := f.engine.Memory.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	meta := entry.Metadata
	if entry.Retracted || meta.State != state || meta.Presumed() != (state == "active") || len(meta.Presumption.Sessions) != sessions ||
		len(meta.Sources) != live || len(meta.SetAside) != aside {
		t.Fatalf("%s: retracted=%t state=%s presumption=%+v live=%d aside=%d, want %s %d/%d/%d", key.ID, entry.Retracted, meta.State,
			meta.Presumption, len(meta.Sources), len(meta.SetAside), state, sessions, live, aside)
	}
	return entry
}

func (f *bundleFixture) bundleLine(t *testing.T, name string) (string, string) {
	t.Helper()
	view := f.memoryRun(t, func(*core.Request) {})
	if reason := excludedFor(view.bundles[len(view.bundles)-1].Excluded, name); reason != "" {
		return "", reason
	}
	for _, text := range strings.Split(view.segment(), "\n") {
		var line memory.BundleLine
		if json.Unmarshal([]byte(text), &line) == nil && line.Name == name {
			return text, ""
		}
	}
	t.Fatalf("no bundle line for %s:\n%s", name, view.segment())
	return "", ""
}

func lineEvidence(t *testing.T, text string) []string {
	t.Helper()
	var line memory.BundleLine
	if err := json.Unmarshal([]byte(text), &line); err != nil {
		t.Fatal(err)
	}
	return line.Evidence
}

func affectedIDs(keys []memory.Key) []string {
	var ids []string
	for _, key := range keys {
		ids = append(ids, key.ID)
	}
	return ids
}

func TestPresumptionForgottenSourceHoldsUntilRestored(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	before, _ := f.bundleLine(t, "preference-tables")
	ask := core.ForgetRequest{Key: memory.Key{Scope: "workspace", Workspace: f.workspace}, RequestID: "forget-first",
		Source: &core.ForgetSource{RunID: core.RunID(p.first.RunID), Sequence: p.first.Sequence, Start: p.first.Start, End: p.first.End}}
	mark, err := f.engine.Forget(t.Context(), ask)
	if err != nil || !slices.Equal(mark.Affected, []memory.Key{p.key}) {
		t.Fatalf("forget affected %v: %v", affectedIDs(mark.Affected), err)
	}
	held := f.settled(t, p.key, "held", 1, 1, 1)
	if held.Revision <= p.revision || held.Metadata.SetAside[0].Quote != "표로 보니까 좋네" {
		t.Fatalf("held revision %d of %d, set aside %+v", held.Revision, p.revision, held.Metadata.SetAside)
	}
	if _, reason := f.bundleLine(t, "preference-tables"); reason != "held" {
		t.Fatalf("a held presumption is %q", reason)
	}
	if again, err := f.engine.Forget(t.Context(), ask); err != nil || again.Entry.Revision != mark.Entry.Revision || len(again.Affected) != 0 {
		t.Fatalf("retried forget: %+v %v", again, err)
	}
	f.settled(t, p.key, "held", 1, 1, 1)

	if lifted := f.restore(t, "lift-first", mark.Entry); !slices.Equal(lifted.Affected, []memory.Key{p.key}) {
		t.Fatalf("lift affected %v", affectedIDs(lifted.Affected))
	}
	f.settled(t, p.key, "active", 2, 2, 0)
	if after, reason := f.bundleLine(t, "preference-tables"); reason != "" || after != before {
		t.Fatalf("restored line %q (%q), want %q", after, reason, before)
	}
}

func TestPresumptionErasedSourceIsScrubbedInPlace(t *testing.T) {
	for name, erase := range map[string]func(*bundleFixture, presumedTables) (memory.Key, uint64, int){
		"forget mark": func(f *bundleFixture, p presumedTables) (memory.Key, uint64, int) {
			mark := f.forgetSpan(t, "forget-first", p.first)
			return mark.Entry.Key, f.settled(t, p.key, "held", 1, 1, 1).Revision, 1
		},
		"explicit record": func(f *bundleFixture, p presumedTables) (memory.Key, uint64, int) {
			return f.explicitAt(t, "decision-tables", p.first).Key, p.revision, 0
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBundleFixture(t)
			p := f.presumedTables(t)
			key, revision, _ := erase(f, p)
			scope, receipt := f.eraseRecords(t, "erase-first", key)
			if !slices.Equal(affectedIDs(scope.Affected), []string{"preference-tables"}) || !slices.Equal(receipt.Affected, scope.Affected) {
				t.Fatalf("scope affected %v, receipt affected %v", affectedIDs(scope.Affected), affectedIDs(receipt.Affected))
			}
			entry := f.settled(t, p.key, "held", 1, 1, 0)
			if entry.Revision != revision || entry.Metadata.Sources[0].Quote != "표가 낫다" {
				t.Fatalf("scrubbed revision %d, want %d; sources %+v", entry.Revision, revision, entry.Metadata.Sources)
			}
			if _, reason := f.bundleLine(t, "preference-tables"); reason != "held" {
				t.Fatalf("a scrubbed presumption is %q", reason)
			}
		})
	}
}

func TestPresumptionThreeSessionsForgetThenErase(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	_, revision := f.withThird(t, p)
	f.settled(t, p.key, "active", 3, 3, 0)

	mark := f.forgetSpan(t, "forget-first", p.first)
	if !slices.Equal(mark.Affected, []memory.Key{p.key}) {
		t.Fatalf("forget affected %v", affectedIDs(mark.Affected))
	}
	forgot := f.settled(t, p.key, "active", 2, 2, 1)
	if forgot.Revision <= revision {
		t.Fatalf("forget wrote no revision: %d", forgot.Revision)
	}
	line, reason := f.bundleLine(t, "preference-tables")
	if got := lineEvidence(t, line); reason != "" || !slices.Equal(got, []string{"표가 최고야", "표가 낫다"}) {
		t.Fatalf("evidence after the forget %q (%q)", got, reason)
	}

	_, receipt := f.eraseRecords(t, "erase-second", f.explicitAt(t, "decision-tables", p.second).Key)
	if !slices.Contains(receipt.Affected, p.key) {
		t.Fatalf("receipt affected %v", affectedIDs(receipt.Affected))
	}
	if erased := f.settled(t, p.key, "held", 1, 1, 1); erased.Revision != forgot.Revision {
		t.Fatalf("the erasure wrote a revision: %d", erased.Revision)
	}
	if _, reason := f.bundleLine(t, "preference-tables"); reason != "held" {
		t.Fatalf("after the erasure the presumption is %q", reason)
	}

	if lifted := f.restore(t, "lift-first", mark.Entry); !slices.Equal(lifted.Affected, []memory.Key{p.key}) {
		t.Fatalf("lift affected %v", affectedIDs(lifted.Affected))
	}
	f.settled(t, p.key, "active", 2, 2, 0)
	line, reason = f.bundleLine(t, "preference-tables")
	if got := lineEvidence(t, line); reason != "" || !slices.Equal(got, []string{"표가 최고야", "표로 보니까 좋네"}) {
		t.Fatalf("evidence after the restore %q (%q)", got, reason)
	}
}

func TestPresumptionAndExplicitSharingASpanThroughForgetAndRestore(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	explicit := *expectStatus(t, f.decide(t, proposed("add", "preference", "preference-layout", "workspace", "explicit",
		"The owner likes a tidy layout.", p.first)), "adopted", "").Entry
	explicitLoads := func(stage string) {
		t.Helper()
		entry, err := f.engine.Memory.Get(explicit.Key)
		if err != nil || entry.Revision != explicit.Revision || entry.Retracted || entry.Metadata.SetAside != nil {
			t.Fatalf("explicit record %s: %+v %v", stage, entry, err)
		}
		if line, reason := f.bundleLine(t, explicit.ID); reason != "" || lineEvidence(t, line) != nil {
			t.Fatalf("explicit record %s: %q %q", stage, line, reason)
		}
	}
	before, _ := f.bundleLine(t, "preference-tables")
	explicitLoads("before")
	mark := f.forgetSpan(t, "forget-first", p.first)
	if !slices.Equal(mark.Affected, []memory.Key{p.key}) {
		t.Fatalf("forget affected %v", affectedIDs(mark.Affected))
	}
	f.settled(t, p.key, "held", 1, 1, 1)
	explicitLoads("after the forget")
	f.restore(t, "lift-first", mark.Entry)
	f.settled(t, p.key, "active", 2, 2, 0)
	explicitLoads("after the restore")
	if after, reason := f.bundleLine(t, "preference-tables"); reason != "" || after != before {
		t.Fatalf("restored line %q (%q), want %q", after, reason, before)
	}
}

func TestPresumptionSettlesWhenARecordCitingItsSourceIsForgotten(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	explicit := f.explicitAt(t, "decision-tables", p.first)
	forgot, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: explicit.Key, RequestID: "forget-decision",
		ExpectedRevision: explicit.Revision})
	if err != nil || !forgot.Entry.Retracted || !slices.Equal(forgot.Affected, []memory.Key{p.key}) {
		t.Fatalf("forget record: %+v affected %v %v", forgot.Entry, affectedIDs(forgot.Affected), err)
	}
	f.settled(t, p.key, "held", 1, 1, 1)
	if restored := f.restore(t, "restore-decision", forgot.Entry); restored.Entry.Retracted ||
		!slices.Equal(restored.Affected, []memory.Key{p.key}) {
		t.Fatalf("restore record: %+v affected %v", restored.Entry, affectedIDs(restored.Affected))
	}
	f.settled(t, p.key, "active", 2, 2, 0)
}

func TestPresumptionRetractedIsNeverSettled(t *testing.T) {
	for name, retract := range map[string]func(*bundleFixture, presumedTables) memory.Entry{
		"forgotten by name": func(f *bundleFixture, p presumedTables) memory.Entry {
			result, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: p.key, RequestID: "forget-presumption", ExpectedRevision: p.revision})
			if err != nil {
				t.Fatal(err)
			}
			return result.Entry
		},
		"contradicted": func(f *bundleFixture, p presumedTables) memory.Entry {
			no, event := f.ownerIn(t, "", "그건 아니야, 표 말고 문장으로 답해")
			retraction := proposed("retract", "preference", "preference-tables", p.key.Scope, "explicit", "", pointAt(no.ID, event, "그건 아니야"))
			retraction.ExpectedRevision = p.revision
			return *expectStatus(t, f.decide(t, retraction), "adopted", "").Entry
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBundleFixture(t)
			p := f.presumedTables(t)
			retracted := retract(f, p)
			mark := f.forgetSpan(t, "forget-first", p.first)
			lifted := f.restore(t, "lift-first", mark.Entry)
			entry, err := f.engine.Memory.Get(p.key)
			if err != nil || entry.Revision != retracted.Revision || !entry.Retracted || len(mark.Affected) != 0 || len(lifted.Affected) != 0 {
				t.Fatalf("a retracted presumption was settled: %+v %v", entry, err)
			}
		})
	}
}

func TestPresumptionSetAsideSurvivesExtraction(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	third, _ := f.withThird(t, p)
	mark := f.forgetSpan(t, "forget-first", p.first)
	forgot := f.settled(t, p.key, "active", 2, 2, 1)
	run, event := f.ownerIn(t, "", "표가 제일 편해")
	fourth := pointAt(run.ID, event, "표가 제일 편해")
	item := expectStatus(t, f.decision(t, presume("preference-tables", "preference", forgot.Revision, p.second, third, fourth)).Items, "adopted", "")
	if item.Entry.Origin.Kind != "memory_policy" {
		t.Fatalf("revision origin %+v", item.Entry.Origin)
	}
	revised := f.settled(t, p.key, "active", 3, 3, 1)
	if revised.Revision != item.Entry.Revision || revised.Metadata.SetAside[0].Quote != "표로 보니까 좋네" {
		t.Fatalf("set aside after extraction: %+v", revised.Metadata.SetAside)
	}
	f.restore(t, "lift-first", mark.Entry)
	f.settled(t, p.key, "active", 4, 4, 0)
	if _, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: mark.Entry.Key, RequestID: "lift-again",
		ExpectedRevision: mark.Entry.Revision, Restore: true}); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("a stale lift was applied: %v", err)
	}
}

func TestPresumptionErasureReachesItsSetAsideSources(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	f.forgetSpan(t, "forget-first", p.first)
	f.settled(t, p.key, "held", 1, 1, 1)
	scope, receipt := f.eraseRecords(t, "erase-presumption", p.key)
	for _, span := range []memory.ExtractionSource{p.first, p.second} {
		if !slices.ContainsFunc(scope.Events, func(e core.ErasedEvent) bool {
			return string(e.RunID) == span.RunID && e.Sequence == span.Sequence && e.Source
		}) {
			t.Fatalf("the erasure does not reach %+v: %+v", span, scope.Events)
		}
	}
	if len(receipt.Records) != 1 || !receipt.Records[0].Erased {
		t.Fatalf("receipt: %+v", receipt.Records)
	}
}

func TestPresumptionRetriedForgetFinishesAnInterruptedSettle(t *testing.T) {
	f := newBundleFixture(t)
	p := f.presumedTables(t)
	entry := f.settled(t, p.key, "active", 2, 2, 0)
	cited := slices.IndexFunc(entry.Metadata.Sources, func(s memory.Source) bool {
		return s.RunID == p.first.RunID && s.Sequence == p.first.Sequence && s.Start == p.first.Start
	})
	project, err := f.engine.Memory.ProjectFor(f.workspace)
	if err != nil || cited < 0 {
		t.Fatalf("project %q %v, cited %d", project, err, cited)
	}
	ask := core.ForgetRequest{Key: memory.Key{Scope: "workspace", Workspace: f.workspace}, RequestID: "forget-first",
		Source: &core.ForgetSource{RunID: core.RunID(p.first.RunID), Sequence: p.first.Sequence, Start: p.first.Start, End: p.first.End}}
	mark := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: f.workspace, ID: "forget-0011223344556677"}, RequestID: ask.RequestID,
		Retract: true, Metadata: &memory.Metadata{V: memory.TypedVersion, Type: memory.MarkType, UID: "m-cccccccccccccccccccc", Project: project,
			Kind: "observed", State: "active", Reason: "Forgotten at the owner's request", Sources: []memory.Source{entry.Metadata.Sources[cited]}, Forgotten: true}}
	if _, err := f.engine.Memory.Apply(t.Context(), mark, memory.Origin{Kind: "owner"}); err != nil {
		t.Fatal(err)
	}
	f.settled(t, p.key, "active", 2, 2, 0)
	retried, err := f.engine.Forget(t.Context(), ask)
	if err != nil || retried.Entry.Key != mark.Key || !slices.Equal(retried.Affected, []memory.Key{p.key}) {
		t.Fatalf("retried forget: %+v affected %v %v", retried.Entry, affectedIDs(retried.Affected), err)
	}
	f.settled(t, p.key, "held", 1, 1, 1)
	if again, err := f.engine.Forget(t.Context(), ask); err != nil || len(again.Affected) != 0 {
		t.Fatalf("a second retry settled %v: %v", affectedIDs(again.Affected), err)
	}
}
