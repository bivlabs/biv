package core

import (
	"context"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCommonMemoryReplaysOnlyAdmittedGenerationDigests(t *testing.T) {
	empty, err := memory.ApplicabilityDigest([]commonMemoryMember{})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		events []Event
		seen   bool
		digest string
	}{
		{"no-generation", []Event{{Kind: "compaction_started", ModelRequest: &ModelRequest{CommonMemorySHA256: "compaction"}}}, false, ""},
		{"legacy-unknown", []Event{{Kind: "model_request", ModelRequest: &ModelRequest{}}}, true, ""},
		{"known-empty", []Event{{Kind: "model_request", ModelRequest: &ModelRequest{CommonMemorySHA256: empty}}}, true, empty},
		{"compaction-cannot-replace", []Event{{Kind: "model_request", ModelRequest: &ModelRequest{CommonMemorySHA256: "generation"}}, {Kind: "compaction_started", ModelRequest: &ModelRequest{CommonMemorySHA256: "compaction"}}, {Kind: "model_request", Purpose: "compaction", ModelRequest: &ModelRequest{CommonMemorySHA256: "other"}}}, true, "generation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, err := replayHistory([]historyRun{{events: test.events}}, false)
			if err != nil || state.commonObserved != test.seen || state.commonDigest != test.digest {
				t.Fatalf("wrong generation provenance: seen=%t digest=%q err=%v", state.commonObserved, state.commonDigest, err)
			}
		})
	}
	if empty == "" {
		t.Fatal("empty set was confused with missing legacy evidence")
	}
}

func TestCommonMemoryReplayHonorsActualForkCuts(t *testing.T) {
	j := aarJournal(t, Run{ID: "history", State: Completed, Request: Request{Workspace: t.TempDir()}},
		Event{Kind: "model_request", ModelRequest: &ModelRequest{CommonMemorySHA256: "earlier-generation"}},
		Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Original answer."}},
		Event{Kind: "model_request", ModelRequest: &ModelRequest{CommonMemorySHA256: "later-generation"}})
	run, _ := j.state()
	for _, test := range []struct {
		through uint64
		want    string
	}{{1, ""}, {3, "earlier-generation"}, {4, "later-generation"}} {
		state, err := replayHistory([]historyRun{{run: run, journal: j, through: test.through, forkCut: true}}, false)
		if err != nil || state.commonDigest != test.want || state.commonObserved != (test.through > 1) {
			t.Fatalf("fork cut %d crossed generation observation: %+v %v", test.through, state, err)
		}
	}
}

func TestCommonMemoryCountAndCompactionNeverEstablishAdmission(t *testing.T) {
	f := newApplicabilityFixture(t)
	f.pair(t)
	f.apply(t, f.change(f.list(t, "")[0], "confirm", "consent"))
	j := f.e.runs["manager"].journal
	recall := &memoryRecall{}
	state := contextState{messages: []provider.Message{{Role: provider.User, Content: "Current request."}}, commonDigest: "earlier", commonObserved: true}
	frame := &memoryFrame{before: "Permanent prefix.", recall: &recall, state: &state}
	ctx := context.WithValue(t.Context(), memoryFrameKey{}, frame)
	counted, err := f.e.memoryModelInput(ctx, j, provider.Input{}, memoryInputBudget, nil)
	if err != nil || counted.System == frame.before || state.commonDigest != "earlier" || !state.commonObserved || frame.callCommon != "" {
		t.Fatalf("counting became generation admission: %+v %v", frame, err)
	}
	prepared := frame.preparedCommon
	compacted, err := f.e.memoryModelInput(ctx, j, provider.Input{}, memoryInputCompact, &ContextPrefix{System: frame.before})
	if err != nil || compacted.System != frame.before || frame.preparedCommon != prepared || state.commonDigest != "earlier" || frame.callCommon != "" {
		t.Fatalf("compaction gained common input or changed generation provenance: %+v %v", frame, err)
	}
}

func TestCommonMemoryUsesPinnedRemainingTypeBudgets(t *testing.T) {
	f := newApplicabilityFixture(t)
	f.pair(t)
	f.apply(t, f.change(f.list(t, "")[0], "confirm", "consent"))
	j := f.e.runs["manager"].journal
	run, _ := j.state()
	get := func() (string, string) {
		t.Helper()
		f.e.mu.Lock()
		defer f.e.mu.Unlock()
		text, digest, err := f.e.commonMemoryInputLocked(t.Context(), j, run, memory.MemoryOn, nil)
		if err != nil {
			t.Fatal(err)
		}
		return text, digest
	}
	before, full := get()
	if before == "" || full == "" {
		t.Fatal("eligible common reference missing before budgeting")
	}
	if err := j.append(Event{Kind: "memory_bundle", Bundle: &MemoryBundle{Budgets: []memory.BundleBudget{{Group: memory.BundleIntentsPreferences, Limit: memory.BundleIntentPreferenceBytes, Bytes: memory.BundleIntentPreferenceBytes, Loaded: 10}}}}); err != nil {
		t.Fatal(err)
	}
	after, digest := get()
	empty, err := memory.ApplicabilityDigest([]commonMemoryMember{})
	if err != nil {
		t.Fatal(err)
	}
	if after != "" || digest != empty || digest == full {
		t.Fatal("common references created another preference budget")
	}
}

func TestCommonMemoryLegacyUnknownIsNotTheKnownEmptySet(t *testing.T) {
	empty, err := memory.ApplicabilityDigest([]commonMemoryMember{})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, digest    string
		observed, reset bool
	}{{"legacy", "", true, true}, {"known-empty", empty, true, false}, {"first-call", "", false, false}} {
		t.Run(test.name, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			j := f.e.runs["manager"].journal
			recall := &memoryRecall{}
			state := contextState{commonDigest: test.digest, commonObserved: test.observed}
			frame := &memoryFrame{before: "Original instructions.", recall: &recall, state: &state}
			ctx := context.WithValue(t.Context(), memoryFrameKey{}, frame)
			_, err := f.e.memoryModelInput(ctx, j, provider.Input{}, memoryInputPrepare, nil)
			if errors.Is(err, errCommonMemoryChanged) != test.reset {
				t.Fatalf("legacy/empty boundary guessed away: %v", err)
			}
		})
	}
}

func TestCommonMemoryFixedConsentUsesCurrentSelectionBookkeeping(t *testing.T) {
	f := newApplicabilityFixture(t)
	entry := f.note(t, "agreement", f.key.Workspace, "agreement", "State evidence behind completed work.")
	view, err := f.e.ListMemoryApplicability(t.Context(), MemoryApplicabilityQuery{ControlKey: f.key, LocalUID: entry.Metadata.UID, LocalRevision: entry.Revision}, f.access)
	if err != nil || len(view.Items) != 1 {
		t.Fatalf("local declaration: %+v %v", view, err)
	}
	f.apply(t, f.change(view.Items[0], "declare", "consent"))
	latest := f.revise(t, entry, "recount", func(c *memory.Change) { c.Metadata.Count = &memory.AgreementCount{N: 3, Last: f.now} })
	snapshot, err := f.e.Memory.ApplicabilitySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	decision := *snapshot.Decisions[0].Applicability
	f.e.mu.Lock()
	selected, _, reason, err := f.e.applicabilityEvidenceLocked().validateApplicabilityLocked(t.Context(), decision, nil)
	f.e.mu.Unlock()
	if err != nil || reason != "" || selected.Metadata.Count == nil || selected.Metadata.Count.N != 3 || selected.Revision != latest.Revision || !selected.UpdatedAt.Equal(latest.UpdatedAt) {
		t.Fatalf("fixed consent froze non-substantive selection bookkeeping: %+v %s %v", selected, reason, err)
	}
	if decision.Evidence[0].NoteRevision != entry.Revision {
		t.Fatal("selection updates replaced the approved original basis")
	}
}

func TestCommonMemoryAdmissionRequiresTheBudgetedCurrentSet(t *testing.T) {
	f := newApplicabilityFixture(t)
	f.pair(t)
	j := f.e.runs["manager"].journal
	recall := &memoryRecall{}
	state := contextState{messages: []provider.Message{{Role: provider.User, Content: "Current request."}}}
	frame := &memoryFrame{before: "Permanent prefix.", recall: &recall, state: &state}
	ctx := context.WithValue(t.Context(), memoryFrameKey{}, frame)
	if _, err := f.e.memoryModelInput(ctx, j, provider.Input{}, memoryInputBudget, nil); err != nil {
		t.Fatal(err)
	}
	f.apply(t, f.change(f.list(t, "")[0], "confirm", "consent-after-budget"))
	if _, err := f.e.memoryModelInput(ctx, j, provider.Input{}, memoryInputGenerate, nil); !errors.Is(err, errCommonMemoryChanged) {
		t.Fatalf("newly approved input bypassed its generation budget: %v", err)
	}
	if state.commonObserved || frame.callCommon != "" {
		t.Fatal("unbudgeted common set was recorded as admitted")
	}
}
