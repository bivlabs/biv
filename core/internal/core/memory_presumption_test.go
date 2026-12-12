package core_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (f *bundleFixture) ownerIn(t *testing.T, session core.SessionID, prompt string) (core.Run, core.Event) {
	t.Helper()
	run := f.submit(t, func(r *core.Request) { r.Prompt, r.OwnerInput, r.SessionID = prompt, &core.OwnerInput{}, session })
	final := completed(t, f.engine, run.ID)
	if final.State != core.Completed {
		t.Fatalf("owner run ended %s: %s", final.State, final.Error)
	}
	event := runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Kind == "message" && e.Message != nil && e.Message.Role == provider.User && e.Message.Content == prompt
	})
	return final, event
}

func (f *bundleFixture) decision(t *testing.T, changes ...memory.ExtractionChange) core.MemoryDecision {
	t.Helper()
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extraction(t, changes...)}, core.MemoryAccess{})
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

const tablesText = "The owner prefers answers laid out as tables."

func presume(name, kind string, revision uint64, sources ...memory.ExtractionSource) memory.ExtractionChange {
	op := "add"
	if revision != 0 {
		op = "revise"
	}
	change := proposed(op, kind, name, "user", "inferred", tablesText, sources...)
	if revision != 0 {
		change.Scope = "workspace"
	}
	if kind == "lesson" {
		change.Scope, change.Content = "workspace", "Table answers land better than prose."
	}
	change.ExpectedRevision = revision
	return change
}

func (f *bundleFixture) heldTables(t *testing.T) (core.Run, memory.ExtractionSource, memory.Entry) {
	t.Helper()
	run, event := f.ownerIn(t, "", "오 이렇게 표로 보니까 좋네")
	source := pointAt(run.ID, event, "표로 보니까 좋네")
	held := expectStatus(t, f.decide(t, presume("preference-tables", "preference", 0, source)), "held", "")
	return run, source, *held.Entry
}

func (f *bundleFixture) confirmedTables(t *testing.T) (core.Run, memory.Entry) {
	t.Helper()
	_, first, held := f.heldTables(t)
	run, event := f.ownerIn(t, "", "이번에도 표가 낫다")
	decision := f.decision(t, presume("preference-tables", "preference", held.Revision, first, pointAt(run.ID, event, "표가 낫다")))
	item := expectStatus(t, decision.Items, "adopted", "")
	return run, *item.Entry
}

func TestPresumptionConfirmsInTheSecondSessionAndLoadsFromTheThird(t *testing.T) {
	f := newBundleFixture(t)
	first, firstSource, held := f.heldTables(t)
	if p := held.Metadata.Presumption; held.Scope != "workspace" || held.Workspace != f.workspace ||
		p == nil || !slices.Equal(p.Sessions, []string{string(first.SessionID)}) || p.ConfirmedIn != "" {
		t.Fatalf("first observation: %+v", held.Metadata)
	}
	early := f.memoryRun(t, func(*core.Request) {})
	if got := excludedFor(early.bundles[0].Excluded, "preference-tables"); got != "held" || strings.Contains(early.segment(), "tables") {
		t.Fatalf("a held presumption loaded (%q):\n%s", got, early.segment())
	}

	second, event := f.ownerIn(t, "", "이번에도 표가 낫다")
	extraction := f.extraction(t, presume("preference-tables", "preference", held.Revision, firstSource, pointAt(second.ID, event, "표가 낫다")))
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction}, core.MemoryAccess{})
	if err != nil {
		t.Fatal(err)
	}
	item := expectStatus(t, decision.Items, "adopted", "")
	meta := item.Entry.Metadata
	sessions := []string{string(first.SessionID), string(second.SessionID)}
	if decision.Counts.Presumed != 1 || meta.Kind != "inferred" || meta.State != "active" || meta.ExpiresAt != nil ||
		!slices.Equal(meta.Presumption.Sessions, sessions) || meta.Presumption.ConfirmedIn != sessions[1] {
		t.Fatalf("second session did not confirm: counts %+v meta %+v %+v", decision.Counts, meta, meta.Presumption)
	}
	report := item.Presumed
	if report == nil || report.Revision != item.Entry.Revision || report.ConfirmedIn != sessions[1] || len(report.Evidence) != 2 {
		t.Fatalf("confirmation report: %+v", report)
	}
	quotes := map[string]string{}
	for _, evidence := range report.Evidence {
		if evidence.Said.IsZero() || evidence.Source.Speaker != "owner" {
			t.Fatalf("evidence: %+v", evidence)
		}
		quotes[evidence.Session] = evidence.Source.Quote
	}
	if quotes[sessions[0]] != "표로 보니까 좋네" || quotes[sessions[1]] != "표가 낫다" {
		t.Fatalf("evidence quotes by session: %v", quotes)
	}
	again, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction}, core.MemoryAccess{})
	if err != nil || again.Counts.Presumed != 1 || again.Items[0].Presumed == nil || again.Items[0].Entry.Revision != item.Entry.Revision {
		t.Fatalf("a retried decision differs: %+v %v", again, err)
	}

	same := f.memoryRun(t, func(r *core.Request) { r.SessionID = second.SessionID })
	if got := excludedFor(same.bundles[0].Excluded, "preference-tables"); got != "confirming_session" {
		t.Fatalf("the confirming session loaded its presumption (%q)", got)
	}

	third := f.memoryRun(t, func(*core.Request) {})
	if !slices.Contains(third.loaded(), "preference-tables") {
		t.Fatalf("third session loaded %v", third.loaded())
	}
	segment := third.segment()
	line := `{"type":"preference","scope":"workspace","name":"preference-tables","text":"` + tablesText +
		`","basis":"presumed","evidence":["표가 낫다","표로 보니까 좋네"]}`
	if !strings.Contains(segment, memory.BundlePresumedNote) || !strings.Contains(segment, line) {
		t.Fatalf("presumption is not marked with its evidence:\n%s", segment)
	}
}

func TestPresumptionSameSessionDoesNotConfirm(t *testing.T) {
	f := newBundleFixture(t)
	first, source, held := f.heldTables(t)
	later, event := f.ownerIn(t, first.SessionID, "이번에도 표가 낫다")
	decision := f.decision(t, presume("preference-tables", "preference", held.Revision, source, pointAt(later.ID, event, "표가 낫다")))
	item := expectStatus(t, decision.Items, "held", "")
	if p := item.Entry.Metadata.Presumption; decision.Counts.Presumed != 0 || item.Presumed != nil || len(p.Sessions) != 1 ||
		len(item.Entry.Metadata.Sources) != 2 || !item.Entry.Metadata.ExpiresAt.Equal(*held.Metadata.ExpiresAt) {
		t.Fatalf("one session confirmed or reset its window: %+v %+v", item, p)
	}
}

func TestPresumptionNonOwnerEvidenceNeverConfirms(t *testing.T) {
	f := newBundleFixture(t)
	_, source, held := f.heldTables(t)
	agentRun, _ := f.said(t, "agent says: Tables read better than prose here.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.Assistant })
	plainRun, plainEvent := f.said(t, "표가 낫다", nil)
	pasted := "> 표가 더 보기 좋다는 의견\n"
	pasteRun, pasteEvent := f.owner(t, pasted)
	revision := held.Revision
	for _, evidence := range []memory.ExtractionSource{pointAt(agentRun, reply, "Tables read better"),
		pointAt(plainRun, plainEvent, "표가 낫다"), pointAt(pasteRun, pasteEvent, "표가 더 보기 좋다")} {
		decision := f.decision(t, presume("preference-tables", "preference", revision, source, evidence))
		item := expectStatus(t, decision.Items, "held", "")
		if decision.Counts.Presumed != 0 || len(item.Entry.Metadata.Presumption.Sessions) != 1 {
			t.Fatalf("non-owner evidence %+v confirmed: %+v", evidence, item.Entry.Metadata.Presumption)
		}
		revision = item.Entry.Revision
	}
}

func TestPresumptionHeldPresumptionExpiresAfterSixtyDays(t *testing.T) {
	f := newBundleFixture(t)
	before := time.Now()
	_, _, held := f.heldTables(t)
	expires := held.Metadata.ExpiresAt
	if expires == nil || expires.Before(before.Add(memory.PresumptionLifetime)) || expires.After(time.Now().Add(memory.PresumptionLifetime)) {
		t.Fatalf("held presumption expiry is not 60 days: %v", expires)
	}
	f.offset.Store(int64(memory.PresumptionLifetime + time.Hour))
	view := f.memoryRun(t, func(*core.Request) {})
	if got := excludedFor(view.bundles[0].Excluded, "preference-tables"); got != "expired" {
		t.Fatalf("an unconfirmed presumption past 60 days is %q", got)
	}
}

func TestPresumptionAgentClientsNeverLoadPresumptions(t *testing.T) {
	f := newBundleFixture(t)
	first, event := f.ownerIn(t, "", "표로 정리하니까 이해가 빠르네")
	lesson := expectStatus(t, f.decide(t, presume("lesson-tables", "lesson", 0, pointAt(first.ID, event, "표로 정리하니까"))), "held", "")
	second, again := f.ownerIn(t, "", "역시 표가 이해가 빠르다")
	confirmed := expectStatus(t, f.decide(t, presume("lesson-tables", "lesson", lesson.Entry.Revision,
		pointAt(second.ID, again, "표가 이해가 빠르다"))), "adopted", "")
	if confirmed.Presumed == nil || len(confirmed.Entry.Metadata.Sources) != 2 {
		t.Fatalf("lesson evidence did not accumulate: %+v", confirmed.Entry.Metadata)
	}
	query := func(r *core.Request) { r.MemoryQuery = "table answers" }
	owner := f.memoryRun(t, query)
	var loaded *memory.Entry
	for i, entry := range owner.projection.Entries {
		if entry.ID == "lesson-tables" {
			loaded = &owner.projection.Entries[i]
		}
	}
	if loaded == nil || !loaded.Presumed || !strings.Contains(owner.system, `"presumed":true`) {
		t.Fatalf("owner projection: %+v", owner.projection)
	}
	agent := f.memoryRun(t, func(r *core.Request) { query(r); r.AgentClient = true })
	if got := excludedFor(agent.projection.Excluded, "lesson-tables"); got != "caller" {
		t.Fatalf("an agent client's run loaded a presumption (%q)", got)
	}
}

func TestPresumptionContradictionRetracts(t *testing.T) {
	f := newBundleFixture(t)
	_, confirmed := f.confirmedTables(t)
	no, event := f.ownerIn(t, "", "그건 아니야, 표 말고 문장으로 답해")
	retract := proposed("retract", "preference", "preference-tables", confirmed.Scope, "explicit", "", pointAt(no.ID, event, "그건 아니야"))
	retract.ExpectedRevision = confirmed.Revision
	expectStatus(t, f.decide(t, retract), "adopted", "")
	view := f.memoryRun(t, func(*core.Request) {})
	if got := excludedFor(view.bundles[0].Excluded, "preference-tables"); got != "retracted" || strings.Contains(view.segment(), "tables") {
		t.Fatalf("a contradicted presumption still loads (%q)", got)
	}
	for _, source := range confirmed.Metadata.Sources {
		again := presume("preference-tables-again", "preference", 0, memory.ExtractionSource{RunID: source.RunID,
			Sequence: source.Sequence, Start: source.Start, End: source.End})
		if item := expectStatus(t, f.decide(t, again), "rejected", "contradicted_evidence"); item.Rule != "C11" {
			t.Fatalf("rule = %q", item.Rule)
		}
	}
}

func TestPresumptionAbsentLeavesRecordsAndBundlesUnchanged(t *testing.T) {
	f := newBundleFixture(t)
	explicit := f.adopt(t, "preference", "preference-quiet", "user", "The owner wants quiet output.", "조용하게 보여줘")
	if explicit.Metadata.Presumption != nil || explicit.Metadata.ExpiresAt != nil {
		t.Fatalf("an explicit record was given a presumption: %+v", explicit.Metadata)
	}
	run, event := f.owner(t, "결정은 표로 남겨")
	decision := f.decision(t, proposed("add", "decision", "decision-tables", "workspace", "inferred",
		"Decisions are recorded as tables.", pointAt(run, event, "결정은 표로 남겨")))
	if item := expectStatus(t, decision.Items, "held", ""); decision.Counts.Presumed != 0 || item.Entry.Metadata.Presumption != nil {
		t.Fatalf("an inferred decision counted presumption sessions: %+v", item.Entry.Metadata)
	}
	view := f.memoryRun(t, func(*core.Request) {})
	if strings.Contains(view.system, memory.BundlePresumedNote) || strings.Contains(view.segment(), "presumed") {
		t.Fatalf("a bundle without presumptions changed:\n%s", view.segment())
	}
}
