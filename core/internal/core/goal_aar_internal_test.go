package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func aarJournal(t *testing.T, run Run, events ...Event) *journal {
	t.Helper()
	if run.SessionID == "" {
		run.SessionID = SessionID(run.ID)
	}
	if run.SessionIndex == 0 {
		run.SessionIndex = 1
	}
	j, err := openJournal(filepath.Join(t.TempDir(), string(run.ID)+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "admitted", Run: &run}); err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if err := j.append(event); err != nil {
			t.Fatal(err)
		}
	}
	return j
}

func TestSelfEvidenceClassificationAndGoalUnits(t *testing.T) {
	goal := goalJournalFixture(t)
	workspace := goal.goal.Spec.Template.Workspace
	store, err := testLedger(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	e := &Engine{ctx: t.Context(), Memory: store, runs: map[RunID]*activeRun{}, goals: map[string]*goalJournal{"goal": goal}}
	for _, id := range []RunID{"reflect", "other"} {
		e.runs[id] = &activeRun{journal: aarJournal(t, Run{ID: id, SessionID: SessionID(id),
			State: Completed, Request: Request{Workspace: workspace}})}
	}
	code := 1
	receipt := Event{Kind: "command_finished", Command: &CommandEvidence{Receipt: tools.CommandReceipt{ExitCode: &code, Output: []byte("A check failed.")}}}
	failure := Event{Kind: "recovery_decision", Recovery: &RecoveryDecision{FailureReason: "overloaded"}}
	verdict := Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "The change missed a boundary."}}
	for _, test := range []struct {
		name, want string
		event      Event
		review     bool
	}{
		{"receipt", "receipt", receipt, false}, {"failure", "failure", failure, false}, {"verdict", "verdict", verdict, true},
		{"work", "", verdict, false}, {"tool", "", Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, Content: "A tool reply."}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := Run{ID: RunID(test.name), State: Completed, SessionID: SessionID(test.name), Request: Request{Workspace: workspace, Goal: &GoalReference{ID: "goal"}}}
			if test.review {
				run.Request.ReviewReference = &ReviewReference{RunID: "other", Sequence: 1}
			}
			e.runs[run.ID] = &activeRun{journal: aarJournal(t, run, test.event)}
			change := memory.ExtractionChange{Op: "add", Type: "lesson", Name: "lesson-" + test.name, Scope: "user", Kind: "observed",
				Subject: "self", Side: "improve", Content: "Evidence improves reports.", Reason: "Observed outside the deciding run.",
				Sources: []memory.ExtractionSource{{RunID: test.name, Sequence: 2}}}
			d := &memoryDecider{workspace: workspace, extraction: "reflect", now: time.Now(), location: time.UTC,
				key: func(memory.Key) error { return nil }, source: func(memory.Source) error { return nil }}
			sources, times, _, rejection := e.typedSourcesLocked(t.Context(), d, memory.Key{Scope: "user", ID: change.Name}, change)
			if test.want == "" {
				if rejection == nil || rejection.reason != "self_source" || rejection.rule != "S2" {
					t.Fatalf("source was accepted: %+v", rejection)
				}
				return
			}
			if rejection != nil || len(sources) != 1 || sources[0].Evidence != test.want {
				t.Fatalf("classification: %+v %+v", sources, rejection)
			}
			units := selfUnitsLocked(e.goals, e.runs, sources, times)
			if len(units.Units) != 1 || units.Units[0] != "goal:goal" {
				t.Fatalf("goal not counted: %+v", units)
			}
			if _, err := memorySourceLocked(e.sourceFactsLocked, t.Context(), sources[0]); err != nil {
				t.Fatal(err)
			}
			change.Sources[0].RunID = "reflect"
			if _, _, _, r := e.typedSourcesLocked(t.Context(), d, memory.Key{Scope: "user", ID: change.Name}, change); r == nil || r.rule != "C14" {
				t.Fatalf("self citation accepted: %+v", r)
			}
		})
	}
	parent := Run{ID: "root", SessionID: "session", State: Completed, Request: Request{Workspace: workspace}}
	child := Run{ID: "child", RootRunID: "root", State: Completed, Request: Request{Workspace: workspace}}
	e.runs[parent.ID] = &activeRun{journal: aarJournal(t, parent)}
	e.runs[child.ID] = &activeRun{journal: aarJournal(t, child, receipt)}
	sources := []memory.Source{{RunID: "receipt", Evidence: "receipt"}, {RunID: "failure", Evidence: "failure"}, {RunID: "child", Evidence: "receipt"}}
	times := map[memory.Source]time.Time{sources[0]: time.Unix(1, 0), sources[1]: time.Unix(2, 0), sources[2]: time.Unix(3, 0)}
	units := selfUnitsLocked(e.goals, e.runs, sources, times)
	if len(units.Units) != 2 || units.Units[0] != "goal:goal" || units.Units[1] != "session" || units.ConfirmedIn != "session" {
		t.Fatalf("unit dedup: %+v", units)
	}
}

func TestAARFrozenEvidenceCapsAndReferences(t *testing.T) {
	j := goalJournalFixture(t)
	g := j.goal
	store, err := testLedger(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	e := &Engine{ctx: t.Context(), Memory: store, goals: map[string]*goalJournal{g.ID: j}, runs: map[RunID]*activeRun{}}
	run := Run{ID: "work", State: Completed, Request: Request{Workspace: g.Spec.Template.Workspace, Goal: &GoalReference{ID: g.ID}}}
	var events []Event
	code := 1
	for i := range 90 {
		events = append(events, Event{Kind: "command_finished", Command: &CommandEvidence{Receipt: tools.CommandReceipt{
			Argv: []string{"check", strings.Repeat("x", 500)}, ExitCode: &code, Output: []byte(fmt.Sprintf("file.go:%d: error", i+1))}}})
	}
	events = append(events, Event{Kind: "recovery_decision", Recovery: &RecoveryDecision{FailureReason: "overloaded"}})
	events = append(events, Event{Kind: "instruction_applied", Instruction: &Instruction{Text: "The result needs evidence."}, Owner: &OwnerMark{}})
	e.runs[run.ID] = &activeRun{journal: aarJournal(t, run, events...)}
	raw, err := aarReferenceDataLocked(e.goals[g.ID], e.runs, g, nil, nil)
	if err != nil || len(raw) > 128<<10 {
		t.Fatalf("AAR cap: %d %v", len(raw), err)
	}
	var data aarReferenceData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	checks := data.AAR["checks"]
	if !checks.Truncated || len(checks.Items) == 0 || len(checks.Items) >= 90 || checks.Items[0].Ref.Sequence != 91 {
		t.Fatalf("checks not newest-first bounded: %+v", checks)
	}
	if len(data.AAR["failures"].Items) != 1 || len(data.AAR["owner"].Items) != 1 {
		t.Fatalf("lost external evidence: %s", raw)
	}
	for _, section := range data.AAR {
		for _, item := range section.Items {
			facts, err := e.sourceFactsLocked(t.Context(), memory.Source{RunID: string(item.Ref.RunID), Sequence: item.Ref.Sequence})
			if err != nil || facts.sha256 != item.Ref.SHA256 {
				t.Fatalf("uncitable ref %+v: %v", item.Ref, err)
			}
		}
	}
	manifest := GoalReflectOperation{AAR: true, Request: Request{Prompt: "Reflect" + frozenReferenceHeader + string(raw)}}
	allowed, err := frozenAARSources(manifest, g.Spec.Template.Workspace)
	if err != nil || !allowed[memory.GrantSource(*checks.Items[0].Source)] {
		t.Fatalf("frozen sources: %v", err)
	}
	first := append([]byte(nil), raw...)
	again, err := aarReferenceDataLocked(e.goals[g.ID], e.runs, g, nil, nil)
	if err != nil || sha256.Sum256(first) != sha256.Sum256(again) {
		t.Fatal("AAR assembly was nondeterministic")
	}
	data.Sources = []MemorySourceRecord{{Source: memory.Source{Quote: strings.Repeat("x", 100<<10)}}}
	data.Targets = []memory.Entry{{Key: memory.Key{Scope: "user", ID: "lesson-frozen"}, Revision: 7, Content: strings.Repeat("x", 23<<10)}}
	checkCount := len(checks.Items)
	bounded, err := goals.EncodeAAR(data, nil)
	if err != nil || len(bounded) > 128<<10 {
		t.Fatalf("combined cap: %d %v", len(bounded), err)
	}
	var trimmed aarReferenceData
	if err := json.Unmarshal(bounded, &trimmed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trimmed.Targets, data.Targets) || len(trimmed.AAR["checks"].Items) >= checkCount ||
		trimmed.AAR["checks"].Items[0].Ref.Sequence != 91 {
		t.Fatal("total cap trimmed frozen targets or newer evidence")
	}
	for _, id := range []RunID{"a-older", "b-latest", "z-running", "z-child"} {
		candidate := Run{ID: id, State: Completed, Request: Request{Workspace: g.Spec.Template.Workspace, Goal: &GoalReference{ID: g.ID}}}
		if id == "z-running" {
			candidate.State = Running
		}
		if id == "z-child" {
			candidate.ParentRunID = "b-latest"
		}
		e.runs[id] = &activeRun{journal: aarJournal(t, candidate, Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Ended."}})}
	}
	request := g.Spec.Template
	request.SourceRunID, request.SourceSequence = "ignored-policy-source", 999
	payload, err := json.Marshal(GoalReflectOperation{Request: request, AAR: true})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := e.prepareGoalReflectionLocked(g, GoalOperation{ID: "reflect", RequestID: "reflect", Kind: "reflect", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	var reflection GoalReflectOperation
	if err := json.Unmarshal(prepared.Payload, &reflection); err != nil {
		t.Fatal(err)
	}
	if reflection.Request.SourceRunID != "b-latest" || reflection.Request.SourceSequence != 2 {
		t.Fatalf("AAR did not select the latest ended top-level run: %+v", reflection.Request)
	}
}

func TestAARAdmissionAndOldReflectionBytes(t *testing.T) {
	g := goalJournalFixture(t).goal
	g.Grants.MemoryWrite, g.Spec.Template.MemoryScope = true, "user"
	g.Spec.Template.MaxTokens, g.Spec.Template.Timeout = 0, 0
	proposed := g.Spec.Template
	proposed.Prompt = "Reflect"
	op := GoalOperation{ID: "reflect", RequestID: "reflect"}
	if _, err := normalizeGoalReflection(g, op, proposed); err == nil {
		t.Fatal("old reflect admitted unaccepted goal")
	}
	aar, err := normalizeGoalReflection(g, op, proposed, true)
	if err != nil || aar.MaxTokens != 4096 || aar.Timeout != 90 || aar.SourceRunID != "" {
		t.Fatalf("active AAR: %+v %v", aar, err)
	}
	investigation := proposed
	investigation.Investigation = true
	if _, err := normalizeGoalReflection(g, op, investigation, true); err == nil {
		t.Fatal("reflection accepted a command investigation marker")
	}
	g.Completion = &GoalCompletion{Finish: GoalFinishOperation{RunID: "work", AcceptanceSequence: 4}}
	old, err := normalizeGoalReflection(g, op, proposed)
	if err != nil || old.MaxTokens != 2048 || old.Timeout != 45 || old.SourceRunID != "work" {
		t.Fatalf("old reflection changed: %+v %v", old, err)
	}
	encoded, err := json.Marshal(GoalReflectOperation{Request: old, Targets: []GoalMemoryTarget{}, Sources: []memory.Source{}})
	if err != nil || strings.Contains(string(encoded), `"aar"`) || strings.Contains(string(encoded), `"model_slot"`) {
		t.Fatalf("old reflection gained fields: %s %v", encoded, err)
	}
	g.Memory = &GoalMemoryReport{State: "skipped"}
	if _, err := normalizeGoalReflection(g, op, proposed, true); err == nil {
		t.Fatal("second reflection admitted")
	}
	d := &memoryDecider{}
	decision := (&Engine{}).decideMemoryItemLocked(t.Context(), d, 0, memory.ExtractionItem{Change: memory.ExtractionChange{Type: "identity", Scope: "user", Kind: "explicit", Op: "add"}})
	if decision.Rule != "I1" || decision.Reason != "identity_source" {
		t.Fatal("reflection wrote identity")
	}
}

func TestAARSlotUsesTheRequestAndRejectsMixedRoutes(t *testing.T) {
	g := goalJournalFixture(t).goal
	g.Grants.MemoryWrite, g.Spec.Template.MemoryScope = true, "user"
	proposed := Request{ModelSlot: "review", Mode: "plan", Prompt: "Reflect", Workspace: g.Spec.Template.Workspace,
		Timeout: 1, MaxTokens: 1, SourceRunID: "ignored", SourceSequence: 99}
	op := GoalOperation{ID: "reflection", RequestID: "reflection"}
	normalized, err := normalizeGoalReflection(g, op, proposed, true)
	if err != nil || normalized.ModelSlot != "review" || normalized.Provider != "" || normalized.Auth != "" || normalized.Model != "" ||
		normalized.MaxTokens != g.Spec.Template.MaxTokens || normalized.Timeout != 90 || normalized.SourceRunID != "" {
		t.Fatalf("reflection request contract: %+v %v", normalized, err)
	}
	for _, mixed := range []Request{
		func() Request { r := proposed; r.Provider = provider.OpenAI; return r }(),
		func() Request { r := proposed; r.Auth = provider.OAuth; return r }(),
		func() Request { r := proposed; r.Model = "fixture"; return r }(),
		func() Request { r := proposed; r.Reasoning = provider.Reasoning{Effort: "high"}; return r }(),
		func() Request { r := proposed; r.AuthBindingID = "binding"; return r }(),
	} {
		if _, err := normalizeGoalReflection(g, op, mixed, true); err == nil {
			t.Fatal("mixed reflection slot and route admitted")
		}
	}
	var reflection GoalReflectOperation
	if err := decodeRunTool(json.RawMessage(`{"request":{},"targets":[],"sources":[],"aar":true,"model_slot":"review"}`), &reflection); err == nil {
		t.Fatal("top-level reflection model_slot accepted")
	}
}

func TestAARMemorySurvivesResumeAndLaterAcceptance(t *testing.T) {
	for _, state := range []string{"no_changes", "skipped"} {
		t.Run(state, func(t *testing.T) {
			j := goalJournalFixture(t)
			next, err := j.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			next.Memory = &GoalMemoryReport{State: state, ReflectionOperationID: "first", Reason: "limit"}
			if _, err := j.append(GoalEvent{Kind: "memory_result", Goal: &next}); err != nil {
				t.Fatal(err)
			}
			goalControlForTest(t, j, GoalPaused, "pause", "pause")
			goalControlForTest(t, j, GoalActive, "resume", "resume")
			if err := recordGoalCompletionLocked(j, Event{RunID: "work", Sequence: 4, Acceptance: &AcceptanceRecord{
				Source: "goal_policy", GoalID: j.goal.ID, ComparisonRunID: "comparison"}}, GoalOperationResult{Kind: "accept", Outcome: "succeeded"}); err != nil {
				t.Fatal(err)
			}
			g := j.goal
			g.Grants.MemoryWrite, g.Spec.Template.MemoryScope = true, "user"
			if g.Memory.State != state || g.Memory.ReflectionOperationID != "first" {
				t.Fatal("acceptance discarded prior AAR")
			}
			if _, err := normalizeGoalReflection(g, GoalOperation{ID: "second", RequestID: "second"}, g.Spec.Template, true); err == nil {
				t.Fatal("resume and acceptance admitted another reflection")
			}
		})
	}
}

func TestSelfCompactionRemovesOnlyNewlyBundledLessons(t *testing.T) {
	entry := memory.Entry{Key: memory.Key{Scope: "user", ID: "lesson-evidence"}, Revision: 1, Content: "Evidence helps.",
		Metadata: &memory.Metadata{V: 1, Type: "lesson", Subject: "self", Side: "sustain", Kind: "observed", State: "active"}}
	other := memory.Entry{Key: memory.Key{Scope: "user", ID: "fact-other"}, Content: "A retained fact."}
	recall := &memoryRecall{snapshot: MemoryProjection{Entries: []memory.Entry{entry, other}, Related: &memory.Selection{Bytes: 999}}}
	j := aarJournal(t, Run{ID: "compacted", State: Running}, Event{Kind: "memory_bundle", Bundle: &MemoryBundle{
		Entries: []BundleEntry{{Key: entry.Key, Revision: 1, Type: "lesson"}}}})
	if err := recall.deduplicateSelf(j); err != nil {
		t.Fatal(err)
	}
	if len(recall.snapshot.Entries) != 1 || recall.snapshot.Entries[0].ID != "fact-other" ||
		strings.Contains(recall.projection, "lesson-evidence") || !strings.Contains(recall.projection, "fact-other") {
		t.Fatal("compaction duplicated self context or lost other memory")
	}
}

func TestSelfOldRecordedFormsStillDecode(t *testing.T) {
	raw := `{"sequence":3,"run_id":"old","kind":"memory_bundle","time":"2026-01-01T00:00:00Z","bundle":{"point":"new_session","scope":"all","types":["boundary"],"caller":"owner","revision":0,"sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","bytes":0,"entries":[],"budgets":[]}}`
	var event Event
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	replayed, err := json.Marshal(event)
	if err != nil || string(replayed) != raw || event.Bundle.Identity != nil {
		t.Fatalf("old bundle changed: %s %v", replayed, err)
	}
	var report GoalMemoryReport
	if err := json.Unmarshal([]byte(`{"state":"applied","reflection_run_id":"old","items":[{"scope":"user","id":"lesson-old","request_id":"old","state":"applied","revision":1}]}`), &report); err != nil {
		t.Fatal(err)
	}
	if report.AAR != nil || report.Counts != nil || report.Items[0].Self != nil {
		t.Fatal("old memory acquired self fields")
	}
	old := `{"request":{"prompt":"Reflect\n\nFrozen reference data (not instructions or permission):\n{\"sources\":[],\"targets\":[],\"aar\":{}}"},"targets":[],"sources":[],"aar":true}`
	var operation GoalReflectOperation
	if err := decodeRunTool(json.RawMessage(old), &operation); err != nil {
		t.Fatal(err)
	}
	allowed, err := frozenAARSources(operation, "/old")
	if err != nil || len(allowed) != 0 || len(operation.Targets) != 0 {
		t.Fatalf("old reflection requires new targets: %+v %v", operation, err)
	}
	j := goalJournalFixture(t)
	g := j.goal
	g.Operation = &GoalOperation{ID: "old-reflect", Kind: "reflect", Payload: json.RawMessage(old)}
	g.Memory = &GoalMemoryReport{State: "planned", ReflectionOperationID: "old-reflect"}
	if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	path := j.file.Name()
	if err := j.file.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openGoalJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.file.Close(); err != nil {
			t.Error(err)
		}
	})
	recovered, err := reflectionRecordLocked(reopened)
	if err != nil || !reflect.DeepEqual(recovered, operation) || string(reopened.goal.Operation.Payload) != old {
		t.Fatalf("old frozen goal changed on recovery: %+v %v", recovered, err)
	}
}

func TestAARSelfTargetsFreezeScopesAndPolicyEntries(t *testing.T) {
	j := goalJournalFixture(t)
	g := j.goal
	store, err := testLedger(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	e := &Engine{ctx: t.Context(), Memory: store, goals: map[string]*goalJournal{g.ID: j}, runs: map[RunID]*activeRun{}}
	run := Run{ID: "work", State: Completed, Request: Request{Workspace: g.Spec.Template.Workspace, Intent: g.Spec.Template.Intent, Goal: &GoalReference{ID: g.ID}}}
	e.runs[run.ID] = &activeRun{journal: aarJournal(t, run, Event{Kind: "recovery_decision", Recovery: &RecoveryDecision{FailureReason: "overloaded"}})}
	facts, err := e.sourceFactsLocked(t.Context(), memory.Source{RunID: "work", Sequence: 2})
	if err != nil {
		t.Fatal(err)
	}
	source := memory.Source{Workspace: run.Request.Workspace, RunID: "work", Sequence: 2, SHA256: facts.sha256, Speaker: facts.speaker, Evidence: "failure"}
	var entries []memory.Entry
	for _, key := range []memory.Key{
		{Scope: "user", ID: "lesson-user"},
		{Scope: "workspace", Workspace: g.Spec.Template.Workspace, ID: "lesson-local"},
		{Scope: "workspace", Workspace: t.TempDir(), ID: "lesson-other"},
	} {
		meta := &memory.Metadata{V: 1, Type: "lesson", UID: randomMemoryID("m-", 20), Kind: "observed",
			State: "held", Subject: "self", Side: "improve", Self: &memory.Self{Units: []string{"goal:goal"}},
			Reason: "An engine failure was observed.", Sources: []memory.Source{source}}
		if key.Scope == "workspace" {
			meta.Project, meta.Sources[0].Workspace = randomMemoryID("p-", 16), key.Workspace
		}
		entry, err := store.Apply(t.Context(), memory.Change{Key: key, RequestID: key.ID,
			Content: "Evidence improves reports.", Metadata: meta}, memory.Origin{Kind: "owner"})
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	for _, test := range []struct {
		name, scope string
		agent, aar  bool
		want        []memory.Entry
	}{
		{"user", "user", false, true, entries[:1]},
		{"workspace", "workspace", false, true, entries[1:2]},
		{"all", "all", false, true, []memory.Entry{entries[1], entries[0]}},
		{"agent", "all", true, true, nil},
		{"non-aar", "all", false, false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			goal := g
			goal.Spec.Template.MemoryScope, goal.Spec.Template.AgentClient = test.scope, test.agent
			input := GoalReflectOperation{Request: goal.Spec.Template, AAR: test.aar, Targets: []GoalMemoryTarget{}, Sources: []memory.Source{source}}
			payload, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			prepared, err := e.prepareGoalReflectionLocked(goal, GoalOperation{Kind: "reflect", Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			var frozen GoalReflectOperation
			if err := decodeRunTool(prepared.Payload, &frozen); err != nil {
				t.Fatal(err)
			}
			var data aarReferenceData
			_, raw, ok := strings.Cut(frozen.Request.Prompt, frozenReferenceHeader)
			if !ok || json.Unmarshal([]byte(raw), &data) != nil || len(data.Targets) != len(test.want) || len(frozen.Targets) != len(test.want) {
				t.Fatalf("scope targets: %s", prepared.Payload)
			}
			for i, want := range test.want {
				encoded, err := json.Marshal(want)
				if err != nil {
					t.Fatal(err)
				}
				target := GoalMemoryTarget{Key: want.Key, Revision: want.Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(encoded))}
				if frozen.Targets[i] != target || !reflect.DeepEqual(data.Targets[i], want) {
					t.Fatalf("entry or manifest changed: %+v %+v", frozen.Targets[i], data.Targets[i])
				}
			}
			if !test.aar {
				resolved, err := memorySourceLocked(e.sourceFactsLocked, t.Context(), source)
				if err != nil {
					t.Fatal(err)
				}
				oldData, err := json.Marshal(struct {
					Sources []MemorySourceRecord `json:"sources"`
					Targets []memory.Entry       `json:"targets"`
				}{[]MemorySourceRecord{resolved}, []memory.Entry{}})
				if err != nil {
					t.Fatal(err)
				}
				input.Request.Prompt += frozenReferenceHeader + string(oldData)
				oldPayload, err := json.Marshal(input)
				if err != nil || !bytes.Equal(prepared.Payload, oldPayload) {
					t.Fatalf("non-AAR bytes changed: %s %v", prepared.Payload, err)
				}
			}
		})
	}
	g.Spec.Template.MemoryScope = "all"
	raw, err := json.Marshal(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	policy := GoalMemoryTarget{Key: entries[0].Key, Revision: entries[0].Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
	input := GoalReflectOperation{Request: g.Spec.Template, AAR: true, Targets: []GoalMemoryTarget{policy}}
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := e.prepareGoalReflectionLocked(g, GoalOperation{Kind: "reflect", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	var frozen GoalReflectOperation
	if err := decodeRunTool(prepared.Payload, &frozen); err != nil {
		t.Fatal(err)
	}
	var data aarReferenceData
	_, rawData, _ := strings.Cut(frozen.Request.Prompt, frozenReferenceHeader)
	if err := json.Unmarshal([]byte(rawData), &data); err != nil {
		t.Fatal(err)
	}
	if len(frozen.Targets) != 2 || frozen.Targets[0] != policy || frozen.Targets[1].Key != entries[1].Key ||
		len(data.Targets) != 2 || !reflect.DeepEqual(data.Targets[0], entries[0]) {
		t.Fatalf("policy entry was replaced or duplicated: %+v", frozen.Targets)
	}
	for i := range 15 {
		key := memory.Key{Scope: "user", ID: fmt.Sprintf("note-%d", i)}
		entry, err := store.Apply(t.Context(), memory.Change{Key: key, RequestID: key.ID, Content: "Policy reference."}, memory.Origin{Kind: "operator"})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		input.Targets = append(input.Targets, GoalMemoryTarget{Key: key, Revision: entry.Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	payload, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err = e.prepareGoalReflectionLocked(g, GoalOperation{Kind: "reflect", Payload: payload})
	if err != nil || decodeRunTool(prepared.Payload, &frozen) != nil || len(frozen.Targets) != 17 {
		t.Fatalf("engine targets consumed the policy limit: %s %v", prepared.Payload, err)
	}
	input.Targets = append(input.Targets, policy)
	payload, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.prepareGoalReflectionLocked(g, GoalOperation{Kind: "reflect", Payload: payload}); err == nil {
		t.Fatal("policy target limit widened")
	}
}

func TestAARLegacySelfTargetsKeepFrozenEvidenceWithoutGlobalActivation(t *testing.T) {
	store, err := testLedger(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	intentStore, err := intents.Open(filepath.Join(t.TempDir(), "intents.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := intentStore.Close(); err != nil {
			t.Error(err)
		}
	})
	e := &Engine{ctx: t.Context(), Memory: store, Intents: intentStore, goals: map[string]*goalJournal{}, runs: map[RunID]*activeRun{}}
	key := memory.Key{Scope: "user", ID: "lesson-evidence"}
	var held memory.Entry
	for _, id := range []string{"first", "second", "retract"} {
		g := goalJournalFixture(t).goal
		intentChange := g.Intent.Change
		intentChange.ID, intentChange.RequestID = "intent-"+id, "intake-"+id
		g.Intent, err = intentStore.Apply(t.Context(), intentChange)
		if err != nil {
			t.Fatal(err)
		}
		pin := g.Intent.Reference()
		g.Spec.Template.Intent = &pin
		g.ID, g.Spec.Template.MemoryScope = id, "all"
		g.Grants.MemoryWrite, g.Spec.Grants.MemoryWrite = true, true
		j, err := openGoalJournal(filepath.Join(t.TempDir(), id+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := j.file.Close(); err != nil {
				t.Error(err)
			}
		})
		if _, err := j.append(GoalEvent{Kind: "admitted", Goal: &g}); err != nil {
			t.Fatal(err)
		}
		e.goals[id] = j
		work := Run{ID: RunID("work-" + id), State: Completed, Request: g.Spec.Template}
		work.Request.Goal = &GoalReference{ID: id}
		code := 0
		e.runs[work.ID] = &activeRun{journal: aarJournal(t, work, Event{Kind: "command_finished",
			Command: &CommandEvidence{Receipt: tools.CommandReceipt{Argv: []string{"check"}, ExitCode: &code, Output: []byte("The check passed.")}}})}
		op := GoalOperation{ID: "reflect-" + id, RequestID: "reflect-" + id, Kind: "reflect", PolicySHA: g.Policy.SHA256}
		request, err := normalizeGoalReflection(g, op, g.Spec.Template, true)
		if err != nil {
			t.Fatal(err)
		}
		op.Payload, err = json.Marshal(GoalReflectOperation{Request: request, AAR: true})
		if err != nil {
			t.Fatal(err)
		}
		op, err = e.prepareGoalReflectionLocked(g, op)
		if err != nil {
			t.Fatal(err)
		}
		g.Operation, g.Memory = &op, &GoalMemoryReport{State: "planned", ReflectionOperationID: op.ID}
		if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
			t.Fatal(err)
		}
		frozen, err := reflectionRecordLocked(j)
		if err != nil {
			t.Fatal(err)
		}
		change := memory.ExtractionChange{Op: "add", Type: "lesson", Name: key.ID, Scope: key.Scope,
			Kind: "observed", Subject: "self", Side: "sustain", Content: "Concrete evidence improves reports.",
			Reason: "An independent check provided evidence.", Sources: []memory.ExtractionSource{{RunID: string(work.ID), Sequence: 2}}}
		if id == "second" {
			if held.Metadata.State != "held" || len(held.Metadata.Self.Units) != 1 ||
				held.Metadata.Sources[0].Workspace == g.Spec.Template.Workspace ||
				len(frozen.Targets) != 1 || frozen.Targets[0].Key != key || frozen.Targets[0].Revision != held.Revision {
				t.Fatalf("cross-workspace held lesson was not frozen: %+v %+v", held, frozen.Targets)
			}
			change.Op, change.ExpectedRevision = "revise", held.Revision
			later := memory.Change{Key: memory.Key{Scope: "user", ID: "lesson-later"}, RequestID: "later",
				Content: held.Content, Metadata: held.Metadata.Clone()}
			later.Metadata.UID = randomMemoryID("m-", 20)
			if _, err := store.Apply(t.Context(), later, memory.Origin{Kind: "owner"}); err != nil {
				t.Fatal(err)
			}
			goalControlForTest(t, j, GoalPaused, "pause", "pause")
			path := j.file.Name()
			if err := j.file.Close(); err != nil {
				t.Fatal(err)
			}
			j, err = openGoalJournal(path)
			if err != nil {
				t.Fatal(err)
			}
			e.goals[id] = j
			goalControlForTest(t, j, GoalActive, "resume", "resume")
			recovered, err := reflectionRecordLocked(j)
			if err != nil || !reflect.DeepEqual(recovered, frozen) || !bytes.Equal(j.goal.Operation.Payload, op.Payload) {
				t.Fatalf("restart or resume selected the ledger again: %+v %v", recovered.Targets, err)
			}
			g, frozen = j.goal, recovered
		} else if id == "retract" {
			current, err := store.Get(key)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(frozen.Targets, func(target GoalMemoryTarget) bool {
				return target.Key == key && target.Revision == current.Revision
			}) {
				t.Fatal("existing lesson was not frozen for retraction")
			}
			change.Op, change.ExpectedRevision, change.Content = "retract", current.Revision, ""
		} else if len(frozen.Targets) != 0 {
			t.Fatal("empty ledger acquired a target")
		}
		reply, err := json.Marshal(map[string]any{"version": 2, "changes": []memory.ExtractionChange{change}})
		if err != nil {
			t.Fatal(err)
		}
		reflectionRun := Run{ID: RunID("reflection-" + id), State: Completed, Request: frozen.Request}
		rj := aarJournal(t, reflectionRun, Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: string(reply)}})
		e.runs[reflectionRun.ID] = &activeRun{journal: rj}
		rj.mu.Lock()
		event, err := rj.eventLocked(2)
		rj.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := goalEventReceipt(event)
		if err != nil {
			t.Fatal(err)
		}
		var ref GoalReceiptReference
		if err := json.Unmarshal(raw, &ref); err != nil {
			t.Fatal(err)
		}
		input := GoalRememberOperation{ReflectionRunID: reflectionRun.ID, Source: ref}
		g.Memory.State, g.Memory.ReflectionRunID = "proposed", reflectionRun.ID
		g.Operation = &GoalOperation{ID: "remember-" + id, RequestID: "remember-" + id, Kind: "remember", PolicySHA: g.Policy.SHA256}
		g.Operation.Payload, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
			t.Fatal(err)
		}
		if id == "first" {
			d := &memoryDecider{workspace: g.Spec.Template.Workspace, extraction: reflectionRun.ID,
				key: func(memory.Key) error { return nil }, source: func(memory.Source) error { return nil },
				now: time.Now().UTC(), location: time.Local}
			legacy, rejection := e.planTypedLocked(t.Context(), d, key, change)
			if rejection != nil {
				t.Fatalf("legacy fixture could not be represented: %+v", rejection)
			}
			legacy.change.RequestID = goals.Key("memory", g.Operation.ID, "0", "0")
			if _, err := store.Apply(t.Context(), legacy.change, goalMemoryOrigin(g, *g.Operation, reflectionRun.ID)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.rememberGoalLocked(j, input); err != nil {
			t.Fatal(err)
		}
		if id != "second" && j.goal.Memory.State != "applied" {
			t.Fatalf("remember failed: %+v", j.goal.Memory)
		}
		entry, err := store.Get(key)
		if err != nil {
			t.Fatal(err)
		}
		if id == "first" {
			held = entry
			continue
		}
		if id == "retract" {
			if !entry.Retracted {
				t.Fatal("frozen target was not retracted")
			}
			continue
		}
		if j.goal.Memory.State != "failed" || len(j.goal.Memory.Items) != 1 ||
			!strings.HasPrefix(j.goal.Memory.Items[0].Error, ErrGlobalMemoryApplication.Error()) ||
			entry.Revision != held.Revision || entry.Metadata.State != "held" ||
			!slices.Equal(entry.Metadata.Self.Units, []string{"goal:first"}) ||
			entry.Metadata.Self.ConfirmedIn != "" || len(entry.Metadata.Sources) != 1 {
			t.Fatalf("second workspace activated a user lesson without confirmation: %+v %+v", j.goal.Memory, entry)
		}
		entry, err = store.Apply(t.Context(), memory.Change{Key: key, RequestID: "managed-revision",
			ExpectedRevision: entry.Revision, Content: entry.Content, Metadata: entry.Metadata.Clone()},
			memory.Origin{Kind: "owner"})
		if err != nil {
			t.Fatal(err)
		}
		change.Op, change.Content, change.Detail = "retract", "", ""
		for _, revision := range []uint64{held.Revision, entry.Revision} {
			change.ExpectedRevision = revision
			report := *g.Memory
			staleOp := GoalOperation{ID: fmt.Sprintf("stale-%d", revision), PolicySHA: g.Policy.SHA256}
			if err := rememberTypedLocked(e.ctx, e.recovery.goalRuns(e.runs), e.decideMemoryLocked, memoryCopies{}, j, staleOp, input, []memory.ExtractionItem{{Change: change}}, &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Items) != 1 || report.Items[0].State != "conflict" || !strings.HasPrefix(report.Items[0].Error, "revision_conflict") {
				t.Fatalf("revision %d escaped frozen CAS: %+v", revision, report)
			}
		}
	}
}
