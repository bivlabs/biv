package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

type recordFixture struct {
	engine    *core.Engine
	workspace string
	release   chan struct{}
	mu        sync.Mutex
	reply     string
	runs      int
}

func newRecordFixture(t *testing.T) *recordFixture {
	t.Helper()
	f := &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})}
	f.engine = budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[0].Content
		switch {
		case prompt == "extract":
			f.mu.Lock()
			defer f.mu.Unlock()
			return provider.Turn{Text: f.reply}, nil
		case prompt == "hold" && len(in.Messages) == 1:
			select {
			case <-f.release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		case strings.HasPrefix(prompt, "agent says: "):
			return provider.Turn{Text: strings.TrimPrefix(prompt, "agent says: ")}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	return f
}

func (f *recordFixture) submit(t *testing.T, mutate func(*core.Request)) core.Run {
	t.Helper()
	f.mu.Lock()
	f.runs++
	id := "record-" + strings.Repeat("r", f.runs)
	f.mu.Unlock()
	input := request(t)
	input.Workspace, input.RequestID = f.workspace, id
	mutate(&input)
	parsed, err := core.ParseRequest(input)
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.engine.Submit(t.Context(), parsed)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *recordFixture) said(t *testing.T, prompt string, owner *core.OwnerInput) (core.RunID, core.Event) {
	t.Helper()
	run := f.submit(t, func(r *core.Request) { r.Prompt, r.OwnerInput = prompt, owner })
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("source run ended %s: %s", final.State, final.Error)
	}
	event := runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Kind == "message" && e.Message != nil && e.Message.Role == provider.User && e.Message.Content == prompt
	})
	return run.ID, event
}

func (f *recordFixture) owner(t *testing.T, prompt string) (core.RunID, core.Event) {
	return f.said(t, prompt, &core.OwnerInput{})
}

func (f *recordFixture) extraction(t *testing.T, changes ...memory.ExtractionChange) core.RunID {
	t.Helper()
	data, err := json.Marshal(map[string]any{"version": 2, "changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	return f.extractionText(t, string(data))
}

func (f *recordFixture) extractionText(t *testing.T, reply string) core.RunID {
	t.Helper()
	f.mu.Lock()
	f.reply = reply
	f.mu.Unlock()
	run := f.submit(t, func(r *core.Request) { r.Prompt, r.Mode, r.MaxTurns = "extract", "plan", 1 })
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("extraction ended %s: %s", final.State, final.Error)
	}
	return run.ID
}

func (f *recordFixture) decide(t *testing.T, changes ...memory.ExtractionChange) []core.MemoryDecisionItem {
	t.Helper()
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extraction(t, changes...)}, core.MemoryAccess{})
	if err != nil {
		t.Fatal(err)
	}
	return decision.Items
}

func pointAt(run core.RunID, event core.Event, part string) memory.ExtractionSource {
	text := event.Message.Content
	if event.Message == nil || !strings.Contains(text, part) {
		panic("fixture span is not in its source")
	}
	start := utf8.RuneCountInString(text[:strings.Index(text, part)])
	return memory.ExtractionSource{RunID: string(run), Sequence: event.Sequence, Start: start, End: start + utf8.RuneCountInString(part)}
}

func proposed(op, kind, name, scope, grade, content string, sources ...memory.ExtractionSource) memory.ExtractionChange {
	return memory.ExtractionChange{Op: op, Type: kind, Name: name, Scope: scope, Kind: grade, Content: content,
		Reason: "Fixture reason", Sources: sources}
}

func expectStatus(t *testing.T, items []core.MemoryDecisionItem, status, reason string) core.MemoryDecisionItem {
	t.Helper()
	if len(items) != 1 || items[0].Status != status || items[0].Reason != reason {
		t.Fatalf("decision = %+v, want %s %s", items, status, reason)
	}
	return items[0]
}

func TestMemoryRecordOwnerInputIsTheOnlyDirectUtterance(t *testing.T) {
	f := newRecordFixture(t)
	said := "메모리는 이 작업 공간 안에서만 쓰고, 시스템 전체에 관한 질문은 나중을 위해 기록만 해둬"
	ownerRun, ownerEvent := f.owner(t, said)
	plainRun, plainEvent := f.said(t, said, nil)
	if ownerEvent.Owner == nil || plainEvent.Owner != nil {
		t.Fatalf("commander mark: owner=%+v plain=%+v", ownerEvent.Owner, plainEvent.Owner)
	}
	content := "Memory stays within this workspace; system-wide questions are only recorded."
	intent := expectStatus(t, f.decide(t, proposed("add", "intent", "intent-memory-scope", "workspace", "explicit", content,
		pointAt(ownerRun, ownerEvent, said))), "adopted", "")
	meta := intent.Entry.Metadata
	if meta == nil || !meta.Typed() || meta.Type != "intent" || !memory.ValidUID(meta.UID) || !memory.ValidProject(meta.Project) ||
		meta.Sources[0].Speaker != "owner" || meta.Sources[0].Quote != said || meta.Sources[0].Workspace != f.workspace ||
		intent.Entry.Origin.Kind != "memory_policy" {
		t.Fatalf("typed record lost engine-filled fields: %+v %+v", intent.Entry, meta)
	}
	expectStatus(t, f.decide(t, proposed("add", "intent", "intent-other", "workspace", "explicit", content,
		pointAt(plainRun, plainEvent, said))), "rejected", "not_direct_utterance")
	read, err := f.engine.ReadMemory(t.Context(), intent.Entry.Key)
	if err != nil || read.RecallStatus != "eligible" {
		t.Fatalf("typed record failed source re-verification: %+v %v", read, err)
	}
}

func TestMemoryRecordInterjectionBecomesBoundary(t *testing.T) {
	f := newRecordFixture(t)
	run := f.submit(t, func(r *core.Request) { r.Prompt = "hold" })
	words := "아 그리고 Photos 파일은 지우지 마"
	if _, err := f.engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "owner-words", Text: words,
		OwnerInput: &core.OwnerInput{}}); err != nil {
		t.Fatal(err)
	}
	close(f.release)
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("relay ended %s: %s", final.State, final.Error)
	}
	applied := runEvent(t, f.engine, run.ID, func(e core.Event) bool { return e.Kind == "instruction_applied" })
	if applied.Owner == nil {
		t.Fatal("interjection lost its commander mark")
	}
	boundary := expectStatus(t, f.decide(t, proposed("add", "boundary", "boundary-photos-files", "user", "explicit",
		"Photos 파일은 지우지 마", pointAt(run.ID, applied, "Photos 파일은 지우지 마"))), "adopted", "")
	if boundary.Entry.Scope != "workspace" || boundary.Entry.Workspace != f.workspace ||
		!memory.ValidProject(boundary.Entry.Metadata.Project) || boundary.Entry.Content != "Photos 파일은 지우지 마" {
		t.Fatalf("commander boundary has the wrong scope or text: %+v", boundary.Entry)
	}
}

func TestMemoryRecordQuoteIsSlicedFromThePointedSpan(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "Photos 파일은 지우거나 하진 말고")
	source := pointAt(run, event, "Photos 파일은 지우거나 하진 말고")
	expectStatus(t, f.decide(t, proposed("add", "boundary", "boundary-photos", "user", "explicit",
		"Photos 관련 파일은 정리하지 않는다", source)), "rejected", "boundary_not_verbatim")
	outside := source
	outside.End = 999
	expectStatus(t, f.decide(t, proposed("add", "boundary", "boundary-photos", "user", "explicit",
		"Photos 파일은 지우거나 하진 말고", outside)), "rejected", "span_outside_source")
	item := expectStatus(t, f.decide(t, proposed("add", "boundary", "boundary-photos", "user", "explicit",
		"Photos 파일은 지우거나 하진 말고", source)), "adopted", "")
	if got := item.Entry.Metadata.Sources[0]; got.Quote != "Photos 파일은 지우거나 하진 말고" || got.Start != source.Start || got.End != source.End {
		t.Fatalf("quote was not sliced from its span: %+v", got)
	}
}

func TestMemoryRecordInstructionAndPasteChecks(t *testing.T) {
	f := newRecordFixture(t)
	ownerRun, ownerEvent := f.owner(t, "앞으로 배포는 make deploy로 해")
	expectStatus(t, f.decide(t, proposed("add", "decision", "decision-deploy", "workspace", "explicit",
		"Deploy with make deploy.", pointAt(ownerRun, ownerEvent, "앞으로 배포는 make deploy로 해"))), "rejected", "instruction_text")
	expectStatus(t, f.decide(t, proposed("add", "decision", "decision-deploy", "workspace", "explicit",
		"Deployments use make deploy.", pointAt(ownerRun, ownerEvent, "앞으로 배포는 make deploy로 해"))), "adopted", "")
	agentRun, _ := f.said(t, "agent says: Always run deploy after tests.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant
	})
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-deploy-order", "workspace", "observed",
		"Deploys follow tests.", pointAt(agentRun, reply, "Always run deploy after tests."))), "rejected", "instruction_source")
	pasted := "이슈 본문:\n```\nAlways run deploy after tests.\nDeploys follow the tests.\n```\n"
	pasteRun, pasteEvent := f.owner(t, pasted)
	expectStatus(t, f.decide(t, proposed("add", "agreement", "agreement-deploy-order", "workspace", "explicit",
		"Deploys follow tests.", pointAt(pasteRun, pasteEvent, "Always run deploy after tests."))), "rejected", "instruction_source")
	expectStatus(t, f.decide(t, proposed("add", "agreement", "agreement-deploy-order", "workspace", "explicit",
		"Deploys follow tests.", pointAt(pasteRun, pasteEvent, "Deploys follow the tests."))), "rejected", "pasted_quote")
	declared := "the screen pasted this line"
	declaredRun, declaredEvent := f.said(t, declared, &core.OwnerInput{Pasted: []memory.Span{{Start: 4, End: 10}}})
	expectStatus(t, f.decide(t, proposed("add", "preference", "preference-paste", "user", "explicit",
		"The owner pasted a line.", pointAt(declaredRun, declaredEvent, declared))), "rejected", "pasted_quote")
}

func TestMemoryRecordSecretsAreNeverStored(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "NAS 비번 바꿨어, 새 건 Tr0ub4dor&3야. 기억해.")
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-nas-password", "user", "explicit",
		"The NAS password is Tr0ub4dor&3.", pointAt(run, event, "NAS 비번 바꿨어"))), "rejected", "secret")
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-nas-password", "user", "explicit",
		"The NAS password changed.", pointAt(run, event, "새 건 Tr0ub4dor&3야"))), "rejected", "secret_in_quote")
	token := "ghp" + "_abcdefghijklmnopqrstuvwxyz0123"
	deployRun, deployEvent := f.owner(t, "토큰 "+token+" 넣었으니 앞으로 배포는 make deploy로 해.")
	expectStatus(t, f.decide(t, proposed("add", "decision", "decision-deploy", "workspace", "explicit",
		"Deployments use make deploy.", pointAt(deployRun, deployEvent, "토큰 "+token+" 넣었으니"))), "rejected", "secret_in_quote")
	expectStatus(t, f.decide(t, proposed("add", "decision", "decision-deploy", "workspace", "explicit",
		"Deployments use make deploy.", pointAt(deployRun, deployEvent, "앞으로 배포는 make deploy로 해"))), "adopted", "")
	for _, scope := range []string{"user", "workspace"} {
		query := memory.Query{Scope: scope, IncludeInactive: true, IncludeRetracted: true}
		if scope == "workspace" {
			query.Workspace = f.workspace
		}
		snapshot, err := f.engine.Memory.Search(query)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(snapshot)
		if strings.Contains(string(raw), "Tr0ub4dor") || strings.Contains(string(raw), token) {
			t.Fatalf("a secret reached the ledger: %s", raw)
		}
	}
}

func TestMemoryRecordRelativeLimitsAndNeverHeldBoundaries(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "다음 주까지는 배포하지 마")
	item := expectStatus(t, f.decide(t, memory.ExtractionChange{Op: "add", Type: "boundary", Name: "boundary-no-deploy",
		Scope: "workspace", Kind: "explicit", Content: "다음 주까지는 배포하지 마", Reason: "Deploys are paused",
		Until: "다음 주까지", Sources: []memory.ExtractionSource{pointAt(run, event, "다음 주까지는 배포하지 마")}}), "adopted", "")
	want, _ := memory.ResolveUntil("다음 주까지", event.Time, time.Local)
	if meta := item.Entry.Metadata; meta.ExpiresAt == nil || !meta.ExpiresAt.Equal(want) || meta.State != "active" {
		t.Fatalf("limit was not resolved from the utterance: %+v want %v", meta, want)
	}
	vagueRun, vagueEvent := f.owner(t, "당분간 배포하지 마")
	vague := expectStatus(t, f.decide(t, memory.ExtractionChange{Op: "add", Type: "boundary", Name: "boundary-pause",
		Scope: "workspace", Kind: "explicit", Content: "당분간 배포하지 마", Reason: "Deploys are paused", Until: "당분간",
		Sources: []memory.ExtractionSource{pointAt(vagueRun, vagueEvent, "당분간 배포하지 마")}}), "adopted", "")
	if meta := vague.Entry.Metadata; meta.State != "active" || !meta.ExpiryUnknown || meta.ExpiresAt != nil {
		t.Fatalf("an unresolvable boundary limit was held or invented: %+v", meta)
	}
	expectStatus(t, f.decide(t, memory.ExtractionChange{Op: "add", Type: "preference", Name: "preference-quiet",
		Scope: "user", Kind: "explicit", Content: "The owner wants quiet output.", Reason: "Stated", Until: "당분간",
		Sources: []memory.ExtractionSource{pointAt(vagueRun, vagueEvent, "당분간 배포하지 마")}}), "held", "")
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-deploy-pause", "workspace", "explicit",
		"Deploys pause next week.", pointAt(run, event, "다음 주까지는 배포하지 마"))), "rejected", "relative_date_in_text")
}

func TestMemoryRecordHandoffExpiresAfterFourteenDays(t *testing.T) {
	f := newRecordFixture(t)
	agentRun, _ := f.said(t, "agent says: Finished the queue; two recall tests remain.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant
	})
	before := time.Now()
	item := expectStatus(t, f.decide(t, proposed("add", "handoff", "handoff-last-session", "workspace", "observed",
		"The queue is finished; two recall tests remain.", pointAt(agentRun, reply, "two recall tests remain"))), "adopted", "")
	expires := item.Entry.Metadata.ExpiresAt
	if expires == nil || expires.Before(before.Add(memory.HandoffLifetime)) || expires.After(time.Now().Add(memory.HandoffLifetime)) {
		t.Fatalf("handoff expiry is not fourteen days: %v", expires)
	}
	expectStatus(t, f.decide(t, proposed("add", "handoff", "handoff-user", "user", "observed",
		"Nothing remains.", pointAt(agentRun, reply, "two recall tests remain"))), "rejected", "invalid")
}

func TestMemoryRecordExternalFactsAndInferencesStartHeld(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "오 이렇게 표로 보니까 좋네")
	expectStatus(t, f.decide(t, proposed("add", "preference", "preference-tables", "user", "inferred",
		"The owner prefers answers laid out as tables.", pointAt(run, event, "표로 보니까 좋네"))), "held", "")
	agentRun, _ := f.said(t, "agent says: The library deprecated the v1 API in 2025.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant
	})
	web := pointAt(agentRun, reply, "deprecated the v1 API")
	web.External = true
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-library-v1", "workspace", "observed",
		"The library deprecated its v1 API.", web)), "held", "")
	expectStatus(t, f.decide(t, proposed("add", "agreement", "agreement-tables", "user", "inferred",
		"Answers are laid out as tables.", pointAt(run, event, "표로 보니까 좋네"))), "rejected", "direct_utterance_required")
}

func TestMemoryRecordEngineOnlyFieldsAreRefused(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "화면에 원시 JSON 보이지 마")
	reply := `{"version":2,"changes":[` +
		`{"op":"add","type":"agreement","name":"agreement-json","scope":"user","expected_revision":0,"kind":"explicit","content":"Raw JSON is never shown.","reason":"r","sources":[{"run_id":"` + string(run) + `","sequence":` + jsonNumber(event.Sequence) + `,"start":0,"end":5,"speaker":"owner"}]},` +
		`{"op":"add","type":"agreement","name":"agreement-json","scope":"user","expected_revision":0,"kind":"explicit","content":"Raw JSON is never shown.","reason":"r","uid":"m-aaaaaaaaaaaaaaaaaaaa","sources":[{"run_id":"` + string(run) + `","sequence":` + jsonNumber(event.Sequence) + `}]}]}`
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extractionText(t, reply)}, core.MemoryAccess{})
	if err != nil || len(decision.Items) != 2 {
		t.Fatal(decision, err)
	}
	for _, item := range decision.Items {
		if item.Status != "rejected" || item.Reason != "engine_only_field" || item.Rule != "C14" {
			t.Fatalf("engine-only field accepted: %+v", item)
		}
	}
}

func jsonNumber(value uint64) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func TestMemoryRecordMergeKeepsOldestAndRecountsAgreements(t *testing.T) {
	f := newRecordFixture(t)
	aRun, aEvent := f.owner(t, "화면에 원시 JSON 보이지 마")
	bRun, bEvent := f.owner(t, "또 JSON이 보이네. 화면에 원시 JSON 보이지 말라고 했잖아.")
	cRun, cEvent := f.owner(t, "JSON 또 보인다. 원시 JSON 보이지 마")
	a := pointAt(aRun, aEvent, "화면에 원시 JSON 보이지 마")
	b := pointAt(bRun, bEvent, "화면에 원시 JSON 보이지 말라고 했잖아")
	c := pointAt(cRun, cEvent, "원시 JSON 보이지 마")
	content := "Raw JSON is never shown on screen."
	raw := expectStatus(t, f.decide(t, proposed("add", "agreement", "agreement-raw-json", "user", "explicit", content, a)), "adopted", "")
	screen := expectStatus(t, f.decide(t, proposed("add", "agreement", "agreement-json-screen", "user", "explicit", content, b)), "adopted", "")
	revise := proposed("revise", "agreement", "agreement-json-screen", screen.Entry.Scope, "explicit", content, b, c)
	revise.ExpectedRevision = screen.Entry.Revision
	revised := expectStatus(t, f.decide(t, revise), "adopted", "")
	if count := revised.Entry.Metadata.Count; count == nil || count.N != 2 {
		t.Fatalf("a repeated source event was counted twice: %+v", count)
	}
	merge := proposed("merge", "agreement", "agreement-json-screen", revised.Entry.Scope, "explicit", content, a)
	merge.ExpectedRevision = revised.Entry.Revision
	merge.Merge = []memory.ExtractionTarget{{Name: "agreement-raw-json", ExpectedRevision: raw.Entry.Revision}}
	merged := expectStatus(t, f.decide(t, merge), "adopted", "")
	meta := merged.Entry.Metadata
	if merged.Entry.ID != "agreement-raw-json" || meta.UID != raw.Entry.Metadata.UID || meta.Count == nil || meta.Count.N != 3 ||
		len(meta.Sources) != 3 || len(meta.Supersedes) != 1 || meta.Supersedes[0] != screen.Entry.Metadata.UID ||
		len(merged.Retracted) != 1 || merged.Retracted[0].ID != "agreement-json-screen" {
		t.Fatalf("merge did not keep the oldest record or recount: %+v %+v", merged, meta)
	}
	for _, source := range meta.Sources {
		if source.Speaker != "owner" {
			t.Fatalf("owner sources were not kept first: %+v", meta.Sources)
		}
	}
	if gone, err := f.engine.Memory.Get(screen.Entry.Key); err != nil || !gone.Retracted {
		t.Fatalf("merged record stayed active: %+v %v", gone, err)
	}
}

func TestMemoryRecordCompareAndSetAndNames(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "테스트는 CGO_ENABLED=0으로 돌려")
	source := pointAt(run, event, "CGO_ENABLED=0")
	fact := proposed("add", "fact", "fact-tests-cgo", "workspace", "explicit", "Tests need CGO_ENABLED=0.", source)
	extraction := f.extraction(t, fact)
	first, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction}, core.MemoryAccess{})
	if err != nil {
		t.Fatal(err)
	}
	stored := expectStatus(t, first.Items, "adopted", "")
	if stored.Entry.Metadata.ReviewDueAt == nil {
		t.Fatal("a fact has no recheck date")
	}
	again, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction}, core.MemoryAccess{})
	if err != nil || again.Items[0].Entry == nil || again.Items[0].Entry.Revision != stored.Entry.Revision {
		t.Fatalf("a replayed decision wrote again: %+v %v", again, err)
	}
	expectStatus(t, f.decide(t, fact), "rejected", "name_exists")
	stale := proposed("revise", "fact", "fact-tests-cgo", "workspace", "explicit", "Tests need CGO_ENABLED=0 and -race.", source)
	stale.ExpectedRevision = stored.Entry.Revision - 1
	expectStatus(t, f.decide(t, stale), "rejected", "revision_conflict")
	for _, name := range []string{"fact_tests", "boundary-tests-cgo", "fact-Tests"} {
		bad := proposed("add", "fact", name, "workspace", "explicit", "Tests need CGO_ENABLED=0.", source)
		if item := f.decide(t, bad)[0]; item.Reason != "invalid_name" || item.Rule != "C2" {
			t.Fatalf("name %q accepted: %+v", name, item)
		}
	}
	denied, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extraction(t,
		proposed("add", "fact", "fact-other", "workspace", "explicit", "Tests need CGO_ENABLED=0.", source))},
		core.MemoryAccess{Key: func(memory.Key) bool { return false }})
	if err != nil || denied.Items[0].Reason != "scope_not_granted" {
		t.Fatalf("an ungranted scope was written: %+v %v", denied, err)
	}
}

func TestMemoryRecordOwnerWordsAreNotSilentlyOverridden(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "스테이징 서버 주소는 staging.internal이야")
	stored := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-host", "workspace", "explicit",
		"The staging host is staging.internal.", pointAt(run, event, "staging.internal"))), "adopted", "")
	agentRun, _ := f.said(t, "agent says: The staging host moved to staging2.internal.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant
	})
	revise := proposed("revise", "fact", "fact-staging-host", "workspace", "observed",
		"The staging host is staging2.internal.", pointAt(agentRun, reply, "staging2.internal"))
	revise.ExpectedRevision = stored.Entry.Revision
	expectStatus(t, f.decide(t, revise), "unresolved", "")
}

func TestMemoryRecordTypedRecordsHaveOneWritePath(t *testing.T) {
	f := newRecordFixture(t)
	run, event := f.owner(t, "화면에 원시 JSON 보이지 마")
	item := expectStatus(t, f.decide(t, proposed("add", "agreement", "agreement-raw-json", "user", "explicit",
		"Raw JSON is never shown on screen.", pointAt(run, event, "화면에 원시 JSON 보이지 마"))), "adopted", "")
	forged := memory.Change{Key: memory.Key{Scope: "user", ID: "agreement-forged"}, RequestID: "forged",
		Content: "Raw JSON is never shown.", Metadata: item.Entry.Metadata}
	if _, err := f.engine.UpdateMemory(t.Context(), forged); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("operator API wrote a typed record: %v", err)
	}
	overwrite := memory.Change{Key: item.Entry.Key, RequestID: "overwrite", ExpectedRevision: item.Entry.Revision, Content: "Show JSON."}
	if _, err := f.engine.UpdateMemory(t.Context(), overwrite); err == nil {
		t.Fatal("an untyped write replaced a typed record")
	}
	if _, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: run}, core.MemoryAccess{}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a build run was decided as an extraction: %v", err)
	}
}
