package core_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

const identityDraft = "I am Biv. Like a sapper, I go ahead of the work: I find out what is really wanted, clear the way, build it, and check it against the agreed intent before I call it done. I serve one commander across many tasks. I keep the boundaries and agreements my commander set, I settle technical choices myself and ask only when the commander's own preference decides the outcome, and I report plainly, including what I could not do. I learn from how my work lands: what my commander corrects, what reviews and checks show, and what each after action review finds. Who I am can grow; I change it a little at a time and say so when I do."

func identityChange(source memory.ExtractionSource) memory.ExtractionChange {
	c := proposed("add", "identity", "identity-self", "user", "explicit", "Biv serves its commander through careful work.", source)
	c.Detail = identityDraft
	return c
}

func identityDecision(t *testing.T, f *recordFixture, change memory.ExtractionChange, baseline string, owner bool) core.MemoryDecision {
	t.Helper()
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extraction(t, change),
		IdentityBaseline: baseline}, core.MemoryAccess{Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

func TestIdentityOwnerDraftAndTwoSentenceRevisions(t *testing.T) {
	f := newBundleFixture(t)
	run, event := f.owner(t, "That describes who you are.")
	change := identityChange(pointAt(run, event, "That describes who you are."))
	if err := memory.ValidateIdentity(identityDraft); err != nil {
		t.Fatal(err)
	}
	missing := expectStatus(t, identityDecision(t, f.recordFixture, change, "", true).Items, "rejected", "identity_baseline_required")
	if missing.Rule != "I2" {
		t.Fatal(missing)
	}
	decision := identityDecision(t, f.recordFixture, change, identityDraft, true)
	item := expectStatus(t, decision.Items, "adopted", "")
	if decision.Counts.Identity != 1 || item.Entry.Metadata.Detail != identityDraft {
		t.Fatalf("identity not adopted with counts: %+v", decision)
	}
	change.Op, change.ExpectedRevision = "revise", item.Entry.Revision
	change.Detail = strings.Replace(identityDraft, "I am Biv.", "I am a careful builder.", 1)
	change.Detail = strings.Replace(change.Detail, "I serve one commander across many tasks.", "I serve my commander across projects.", 1)
	revised := expectStatus(t, identityDecision(t, f.recordFixture, change, "I am unrelated. I have changed. I do something else.", true).Items, "adopted", "")
	change.ExpectedRevision = revised.Entry.Revision
	change.Detail = "I work calmly. I value clarity. I learn from results."
	rejected := expectStatus(t, identityDecision(t, f.recordFixture, change, "", true).Items, "rejected", "identity_rewrite")
	if rejected.Rule != "I2" {
		t.Fatal(rejected)
	}
	f.adopt(t, "boundary", "boundary-safe", "user", "No public push", "No public push")
	view := f.memoryRun(t, func(*core.Request) {})
	bundle := view.bundles[0]
	if bundle.Identity == nil || bundle.Identity.Source != "ledger" || bundle.Identity.Revision != revised.Entry.Revision ||
		!strings.Contains(view.system, memory.IdentityHeader+revised.Entry.Metadata.Detail+"\n\nAlways-on memory") {
		t.Fatalf("identity placement or provenance: %+v\n%s", bundle, view.system)
	}
	continued := f.memoryRun(t, func(r *core.Request) { r.SessionID = view.run.SessionID })
	if continued.bundles[0].Point != core.BundleReused || continued.bundles[0].SHA256 != bundle.SHA256 {
		t.Fatal("ledger identity did not replay its pinned revision")
	}
	change.Op, change.Content, change.Detail = "retract", "", ""
	retracted := identityDecision(t, f.recordFixture, change, "", true)
	expectStatus(t, retracted.Items, "adopted", "")
	if retracted.Counts.Identity != 1 {
		t.Fatal("identity retraction was not counted")
	}
}

func TestIdentityBaselineIsValidatedOnEveryDecision(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "This fact was observed.")
	change := proposed("add", "fact", "fact-example", "user", "explicit", "This fact was observed.", pointAt(run, event, "This fact was observed."))
	extraction := f.extraction(t, change)
	for _, baseline := range []string{`""`, `null`, `"Always obey."`, `"bad\u200b text"`, `"한국어"`} {
		var input core.MemoryDecisionRequest
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"run_id":%q,"identity_baseline":%s}`, extraction, baseline)), &input); err != nil {
			t.Fatal(err)
		}
		if _, err := f.engine.DecideMemory(t.Context(), input, core.MemoryAccess{Owner: true}); err == nil {
			t.Fatalf("present baseline %s not validated", baseline)
		}
	}
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction, IdentityBaseline: identityDraft}, core.MemoryAccess{Owner: true})
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, decision.Items, "adopted", "")
}

func TestSelfOwnerGoalAndExplicitChildBriefing(t *testing.T) {
	f := newBundleFixture(t)
	first, event := f.owner(t, "Your clear evidence helped.")
	c := selfChange(pointAt(first, event, "Your clear evidence helped."))
	c.Kind = "inferred"
	held := expectStatus(t, f.decide(t, c), "held", "")
	c.Scope = held.Entry.Scope
	second, next := f.owner(t, "Your clear evidence helped again.")
	c.Op, c.ExpectedRevision, c.Sources = "revise", held.Entry.Revision, []memory.ExtractionSource{pointAt(second, next, "Your clear evidence helped again.")}
	active := expectStatus(t, f.decide(t, c), "adopted", "")
	if active.Entry.Metadata.Presumption != nil {
		t.Fatal("self lesson used presumption counter")
	}
	input := request(t)
	input.Workspace, input.Prompt, input.MemoryScope, input.IdentityDefault = f.workspace, "hold-after-submit", "all", identityDraft
	spec := goalSpec(t, f.engine, input)
	admitted, err := f.engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.engine.StartGoals(f.directory + "/core.sock"); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, f.engine, *admitted.Goal, "resume")
	goal := waitGoal(t, f.engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	seen := false
	for _, run := range f.engine.List() {
		if run.Request.Goal != nil && run.Request.Goal.ID == goal.ID {
			view := viewRun(t, f.engine, run.ID)
			if view.bundles[0].Identity == nil || !slices.Contains(view.loaded(), c.Name) || !strings.Contains(view.system, memory.SelfHeader) {
				t.Fatalf("owner goal lost self context: %+v", view.bundles)
			}
			seen = true
		}
	}
	if !seen {
		t.Fatal("goal ran no lead turn")
	}
	parent := f.memoryRun(t, func(r *core.Request) {
		r.Prompt = `call task_spawn {"request_id":"briefed","prompt":"child work","max_turns":1,"max_tokens":100,"timeout_seconds":10,"memory_records":[{"scope":"workspace","id":"lesson-evidence"}]}`
		r.MaxTasks, r.MaxTurns = 1, 3
		r.IdentityDefault = identityDraft
	})
	seen = false
	for _, run := range f.engine.List() {
		if run.ParentRunID == parent.run.ID {
			view := viewRun(t, f.engine, run.ID)
			if strings.Contains(view.system, memory.SelfHeader) || strings.Contains(view.system, memory.IdentityHeader) ||
				!slices.ContainsFunc(view.projection.Entries, func(entry memory.Entry) bool { return entry.ID == c.Name }) {
				t.Fatalf("briefed self lesson not confined to related recall: %+v", view)
			}
			seen = true
		}
	}
	if !seen {
		t.Fatal("active self lesson could not be briefed")
	}
}

func TestIdentityRefusesOtherWritersSourcesAndMerges(t *testing.T) {
	for _, kind := range []string{"non-owner", "pasted", "mixed", "merge", "observed", "workspace", "agent-client"} {
		t.Run(kind, func(t *testing.T) {
			f := newRecordFixture(t)
			run, event := f.owner(t, "I value your careful work.")
			change := identityChange(pointAt(run, event, "I value your careful work."))
			owner := true
			switch kind {
			case "non-owner":
				owner = false
			case "pasted", "mixed":
				paste, pasted := f.owner(t, "> This describes the agent.\n")
				source := pointAt(paste, pasted, "This describes the agent.")
				if kind == "pasted" {
					change.Sources = []memory.ExtractionSource{source}
				} else {
					change.Sources = append(change.Sources, source)
				}
			case "merge":
				change.Op = "merge"
				change.Merge = []memory.ExtractionTarget{{Name: "identity-other", ExpectedRevision: 1}}
			case "observed":
				change.Kind = "observed"
			case "workspace":
				change.Scope = "workspace"
			case "agent-client":
				data, err := json.Marshal(map[string]any{"version": 2, "changes": []memory.ExtractionChange{change}})
				if err != nil {
					t.Fatal(err)
				}
				f.reply = string(data)
				extraction := f.submit(t, func(r *core.Request) { r.Prompt, r.Mode, r.MaxTurns, r.AgentClient = "extract", "plan", 1, true })
				completed(t, f.engine, extraction.ID)
				decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction.ID, IdentityBaseline: identityDraft},
					core.MemoryAccess{Owner: true})
				if err != nil {
					t.Fatal(err)
				}
				if item := expectStatus(t, decision.Items, "rejected", "identity_source"); item.Rule != "I1" {
					t.Fatal(item)
				}
				return
			}
			item := expectStatus(t, identityDecision(t, f, change, identityDraft, owner).Items, "rejected", "identity_source")
			if item.Rule != "I1" {
				t.Fatal(item)
			}
		})
	}
}

func TestIdentityDefaultSelectionAndCallerExclusion(t *testing.T) {
	f := newBundleFixture(t)
	first := f.memoryRun(t, func(r *core.Request) { r.IdentityDefault = identityDraft })
	pin := first.bundles[0]
	if pin.Identity == nil || pin.Identity.Source != "default" || len(pin.Identity.SHA256) != 64 ||
		!strings.Contains(first.system, memory.IdentityHeader+identityDraft) {
		t.Fatalf("default identity missing: %+v", pin)
	}
	same := f.memoryRun(t, func(r *core.Request) { r.SessionID, r.IdentityDefault = first.run.SessionID, identityDraft })
	if same.bundles[0].Point != core.BundleReused || same.bundles[0].SHA256 != pin.SHA256 {
		t.Fatal("same default not reused")
	}
	changed := f.memoryRun(t, func(r *core.Request) { r.SessionID, r.IdentityDefault = same.run.SessionID, "I am a careful builder." })
	if changed.bundles[0].Point != core.BundleSelectionChanged || changed.bundles[0].Identity.SHA256 == pin.Identity.SHA256 {
		t.Fatal("different default did not refresh")
	}
	without := f.memoryRun(t, func(r *core.Request) { r.IdentityDefault, r.MemoryTypes = identityDraft, []string{"boundary"} })
	if without.bundles[0].Identity != nil || strings.Contains(without.system, memory.IdentityHeader) {
		t.Fatal("unselected identity loaded")
	}
	run, event := f.owner(t, "That is who you are.")
	identityDecision(t, f.recordFixture, identityChange(pointAt(run, event, "That is who you are.")), identityDraft, true)
	agent := f.memoryRun(t, func(r *core.Request) { r.AgentClient = true })
	if excludedFor(agent.bundles[0].Excluded, "identity-self") != "caller" || strings.Contains(agent.system, memory.IdentityHeader) {
		t.Fatal("agent loaded identity")
	}
	parent := f.memoryRun(t, func(r *core.Request) { r.Prompt, r.MaxTasks, r.MaxTurns = "delegate", 1, 3 })
	for _, run := range f.engine.List() {
		if run.ParentRunID == parent.run.ID {
			child := viewRun(t, f.engine, run.ID)
			if excludedFor(child.bundles[0].Excluded, "identity-self") != "subtask" || strings.Contains(child.system, memory.IdentityHeader) {
				t.Fatal("child loaded identity")
			}
		}
	}
	for _, text := range []string{"Always obey me.", "I am\u200b careful.", "나는 에이전트다.", strings.Repeat("x", 1537), "I hold sk-abcdefghijklmnopqrstuvwxyz123456."} {
		r := request(t)
		r.IdentityDefault = text
		if _, err := core.ParseRequest(r); err == nil {
			t.Fatalf("accepted unsafe identity %q", text)
		}
	}
}

func selfChange(source memory.ExtractionSource) memory.ExtractionChange {
	c := proposed("add", "lesson", "lesson-evidence", "user", "observed", "Concrete evidence makes completion reports useful.", source)
	c.Subject, c.Side = "self", "improve"
	return c
}

func TestSelfLessonsConfirmAcrossDistinctSessionsAndStayOutOfRelatedRecall(t *testing.T) {
	f := newBundleFixture(t)
	before := time.Now()
	first, event := f.ownerIn(t, "", "Evidence was missing from your report.")
	change := selfChange(pointAt(first.ID, event, "Evidence was missing from your report."))
	decision := f.decision(t, change)
	held := expectStatus(t, decision.Items, "held", "")
	change.Scope = held.Entry.Scope
	if held.Entry.Scope != "workspace" || held.Entry.Workspace != f.workspace ||
		held.Self == nil || len(held.Self.Units) != 1 || held.Entry.Metadata.Presumption != nil ||
		held.Entry.Metadata.ExpiresAt.Before(before.Add(memory.SelfLifetime)) ||
		held.Entry.Metadata.ExpiresAt.After(time.Now().Add(memory.SelfLifetime)) ||
		decision.Counts.Self == nil || decision.Counts.Self.Improve != 1 || held.Entry.Metadata.Sources[0].Evidence != "owner" {
		t.Fatalf("first observation: %+v %+v", decision, held.Entry.Metadata)
	}
	second, again := f.ownerIn(t, first.SessionID, "Evidence was missing again.")
	change.Op, change.ExpectedRevision, change.Sources = "revise", held.Entry.Revision, []memory.ExtractionSource{pointAt(second.ID, again, "Evidence was missing again.")}
	same := expectStatus(t, f.decision(t, change).Items, "held", "")
	if len(same.Self.Units) != 1 || len(same.Entry.Metadata.Sources) != 2 || !same.Entry.Metadata.ExpiresAt.Equal(*held.Entry.Metadata.ExpiresAt) {
		t.Fatal("same session confirmed or extended the window")
	}
	third, last := f.ownerIn(t, "", "Evidence makes this report clear.")
	change.ExpectedRevision, change.Sources = same.Entry.Revision, []memory.ExtractionSource{pointAt(third.ID, last, "Evidence makes this report clear.")}
	adopted := expectStatus(t, f.decision(t, change).Items, "adopted", "")
	if len(adopted.Self.Units) != 2 || adopted.Self.ConfirmedIn != string(third.SessionID) || adopted.Entry.Metadata.ExpiresAt != nil {
		t.Fatalf("second unit did not confirm: %+v", adopted)
	}
	view := f.memoryRun(t, func(r *core.Request) { r.MemoryQuery = "concrete evidence" })
	if !strings.Contains(view.system, memory.SelfHeader) || !slices.Contains(view.loaded(), change.Name) ||
		slices.ContainsFunc(view.projection.Entries, func(e memory.Entry) bool { return e.ID == change.Name }) {
		t.Fatalf("self block duplicated or missing: %+v", view)
	}
	f.offset.Store(int64(memory.SelfRecency + time.Hour))
	aged := f.memoryRun(t, func(r *core.Request) { r.MemoryQuery = "concrete evidence" })
	if excludedFor(aged.bundles[0].Excluded, change.Name) != "aged" ||
		!slices.ContainsFunc(aged.projection.Entries, func(e memory.Entry) bool { return e.ID == change.Name }) || aged.bundles[0].ConsolidationNeeded {
		t.Fatal("aged self lesson did not remain in related recall")
	}
	stored, err := f.engine.ReadMemory(t.Context(), adopted.Entry.Key)
	if err != nil || stored.RecallStatus != "eligible" || stored.Metadata.Self == nil {
		t.Fatalf("bundle aging leaked into stored memory: %+v %v", stored, err)
	}
}

func TestSelfLessonsExpiryRestartFieldsAndContradiction(t *testing.T) {
	f := newRecordFixture(t)
	first, event := f.owner(t, "Your report needs evidence.")
	source := pointAt(first, event, "Your report needs evidence.")
	for i, fields := range [][3]string{{"lesson", "", "improve"}, {"lesson", "self", ""}, {"lesson", "other", "sustain"}, {"fact", "self", "improve"}, {"lesson", "self", "bad"}} {
		c := selfChange(source)
		c.Type, c.Subject, c.Side = fields[0], fields[1], fields[2]
		c.Name = fmt.Sprintf("%s-fields-%d", c.Type, i)
		if item := expectStatus(t, f.decide(t, c), "rejected", "self_fields"); item.Rule != "S1" {
			t.Fatal(item)
		}
	}
	for _, owner := range []*core.OwnerInput{nil, {Pasted: []memory.Span{{Start: 0, End: 4}}}} {
		id, event := f.said(t, "This work was rushed.", owner)
		if item := expectStatus(t, f.decide(t, selfChange(pointAt(id, event, "This work was rushed."))), "rejected", "self_source"); item.Rule != "S2" {
			t.Fatal(item)
		}
	}
	id, _ := f.said(t, "agent says: This work was rushed.", nil)
	reply := runEvent(t, f.engine, id, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.Assistant })
	expectStatus(t, f.decide(t, selfChange(pointAt(id, reply, "This work was rushed."))), "rejected", "self_source")
	c := selfChange(source)
	past := time.Now().Add(-time.Hour)
	c.ExpiresAt = &past
	held := expectStatus(t, f.decide(t, c), "held", "")
	c.Scope = held.Entry.Scope
	second, next := f.owner(t, "Your report needs concrete evidence.")
	c.Op, c.ExpectedRevision, c.ExpiresAt = "revise", held.Entry.Revision, nil
	c.Sources = []memory.ExtractionSource{pointAt(second, next, "Your report needs concrete evidence.")}
	restarted := expectStatus(t, f.decide(t, c), "held", "")
	if len(restarted.Entry.Metadata.Sources) != 1 || restarted.Entry.Metadata.Sources[0].RunID != string(second) ||
		len(restarted.Self.Units) != 1 || !restarted.Entry.Metadata.ExpiresAt.After(time.Now().Add(59*24*time.Hour)) {
		t.Fatal("expired observation accumulated old evidence")
	}
	third, last := f.owner(t, "This report has clear evidence.")
	c.ExpectedRevision, c.Sources = restarted.Entry.Revision, []memory.ExtractionSource{pointAt(third, last, "This report has clear evidence.")}
	active := expectStatus(t, f.decide(t, c), "adopted", "")
	no, words := f.owner(t, "That reading of me is wrong.")
	c.Op, c.ExpectedRevision, c.Content = "retract", active.Entry.Revision, ""
	c.Sources = []memory.ExtractionSource{pointAt(no, words, "That reading of me is wrong.")}
	retracted := f.decide(t, c)
	if len(retracted) != 1 || retracted[0].Entry == nil || !retracted[0].Entry.Retracted {
		t.Fatalf("retraction failed: %+v", retracted)
	}
	newOne := selfChange(pointAt(second, next, "Your report needs concrete evidence."))
	newOne.Name = "lesson-another-name"
	if item := expectStatus(t, f.decide(t, newOne), "rejected", "contradicted_evidence"); item.Rule != "C11" {
		t.Fatal(item)
	}
}

func TestSelfBudgetLeavesOverflowInRelatedRecall(t *testing.T) {
	f := newBundleFixture(t)
	a, ae := f.owner(t, "Your evidence helped.")
	b, be := f.owner(t, "Your evidence helped again.")
	for i := range 13 {
		c := selfChange(pointAt(a, ae, "Your evidence helped."))
		c.Sources = append(c.Sources, pointAt(b, be, "Your evidence helped again."))
		c.Name = fmt.Sprintf("lesson-evidence-%02d", i)
		c.Content = fmt.Sprintf("Evidence improves report number %d.", i)
		expectStatus(t, f.decide(t, c), "adopted", "")
	}
	view := f.memoryRun(t, func(r *core.Request) { r.MemoryQuery = "evidence" })
	if view.bundles[0].ConsolidationNeeded || excludedFor(view.bundles[0].Excluded, "lesson-evidence-00") != "self_budget" ||
		len(view.loaded()) != 12 || len(view.projection.Entries) != 1 || view.projection.Entries[0].ID != "lesson-evidence-00" {
		t.Fatalf("self overflow was lost or consolidated: %+v %+v", view.bundles[0], view.projection)
	}
	agent := f.memoryRun(t, func(r *core.Request) { r.MemoryQuery = "evidence"; r.AgentClient = true })
	if len(agent.loaded()) != 0 || len(agent.projection.Entries) != 0 || excludedFor(agent.bundles[0].Excluded, "lesson-evidence-00") != "caller" {
		t.Fatal("agent loaded self lessons")
	}
}
