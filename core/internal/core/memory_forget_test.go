package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

type forgetFixture struct {
	*recordFixture
	entered chan struct{}
	gate    chan struct{}
	seen    chan []provider.Message
}

func newForgetFixture(t *testing.T) *forgetFixture {
	t.Helper()
	f := &forgetFixture{recordFixture: &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})},
		entered: make(chan struct{}, 4), gate: make(chan struct{}), seen: make(chan []provider.Message, 4)}
	f.engine = budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[0].Content
		switch {
		case prompt == "extract":
			f.mu.Lock()
			defer f.mu.Unlock()
			return provider.Turn{Text: f.reply}, nil
		case prompt == "hold then search" && len(in.Messages) == 1:
			f.entered <- struct{}{}
			select {
			case <-f.gate:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "search", Name: "memory_search",
				Arguments: json.RawMessage(`{"scope":"workspace","query":"push"}`)}}}, nil
		case prompt == "hold then search":
			f.seen <- slices.Clone(in.Messages)
		case strings.HasPrefix(prompt, "call ") && len(in.Messages) == 1:
			name, arguments, _ := strings.Cut(strings.TrimPrefix(prompt, "call "), " ")
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call", Name: name, Arguments: json.RawMessage(arguments)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	return f
}

func (f *forgetFixture) readConversation(t *testing.T, run core.RunID, sequence uint64) provider.Message {
	t.Helper()
	reader := f.submit(t, func(r *core.Request) {
		r.Prompt = fmt.Sprintf(`call conversation_read {"run_id":%q,"sequence":%d}`, run, sequence)
		r.MemoryScope, r.MaxTurns = "workspace", 2
	})
	if final := completed(t, f.engine, reader.ID); final.State != core.Completed {
		t.Fatalf("reader ended %s: %s", final.State, final.Error)
	}
	return *runEvent(t, f.engine, reader.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.ToolRole
	}).Message
}

func searched(t *testing.T, f *recordFixture, query string) []core.ConversationMatch {
	t.Helper()
	result, err := f.engine.SearchConversations(t.Context(), core.ConversationQuery{Workspace: f.workspace, Query: query},
		func(core.Run) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	return result.Matches
}

func matchedRun(matches []core.ConversationMatch, run core.RunID) bool {
	return slices.ContainsFunc(matches, func(m core.ConversationMatch) bool { return m.RunID == run })
}

func TestForgetRecordIsNeverReAddedNorReturnedToAModel(t *testing.T) {
	f := newForgetFixture(t)
	said, event := f.owner(t, "스테이징 서버 주소는 10.0.3.7이야")
	fact := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-host", "workspace", "explicit",
		"The staging server is 10.0.3.7.", pointAt(said, event, "스테이징 서버 주소는 10.0.3.7이야"))), "adopted", "")
	forgotten, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: fact.Entry.Key, RequestID: "forget-host",
		ExpectedRevision: fact.Entry.Revision})
	if err != nil || !forgotten.Entry.Retracted || !forgotten.Entry.Metadata.Forgotten || forgotten.Entry.Origin.Kind != "owner" {
		t.Fatalf("forget: %+v %v", forgotten.Entry, err)
	}

	again, againEvent := f.owner(t, "스테이징 서버는 10.0.3.7이라니까")
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-host", "workspace", "explicit",
		"The staging server is 10.0.3.7.", pointAt(again, againEvent, "스테이징 서버는 10.0.3.7이라니까"))), "rejected", "forgotten")
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-ip", "workspace", "explicit",
		"The staging address is 10.0.3.7.", pointAt(said, event, "10.0.3.7"))), "rejected", "forgotten_source")
	revise := proposed("revise", "fact", "fact-staging-host", "workspace", "explicit", "The staging server is 10.0.3.8.",
		pointAt(again, againEvent, "스테이징 서버는 10.0.3.7이라니까"))
	revise.ExpectedRevision = forgotten.Entry.Revision
	if item := expectStatus(t, f.decide(t, revise), "rejected", "forgotten"); item.Rule != "C6" {
		t.Fatalf("rejection rule: %+v", item)
	}

	if matches := searched(t, f.recordFixture, "스테이징 서버"); matchedRun(matches, said) || !matchedRun(matches, again) {
		t.Fatalf("raw search: %+v", matches)
	}
	if hidden := f.readConversation(t, said, event.Sequence); !hidden.IsError || strings.Contains(hidden.Content, "10.0.3.7") {
		t.Fatalf("conversation_read returned a forgotten source: %+v", hidden)
	}
	if shown := f.readConversation(t, again, againEvent.Sequence); shown.IsError || !strings.Contains(shown.Content, "10.0.3.7이라니까") {
		t.Fatalf("conversation_read hid an event nobody forgot: %+v", shown)
	}
}

func TestForgetMarkCoversWordsNotYetRecorded(t *testing.T) {
	f := newForgetFixture(t)
	said, event := f.owner(t, "참고로 공유기 관리자 주소는 192.168.0.1이야")
	span := pointAt(said, event, "공유기 관리자 주소는 192.168.0.1이야")
	ask := core.ForgetRequest{Key: memory.Key{Scope: "workspace", Workspace: f.workspace}, RequestID: "forget-router",
		Source: &core.ForgetSource{RunID: said, Sequence: event.Sequence, Start: span.Start, End: span.End}}
	marked, err := f.engine.Forget(t.Context(), ask)
	if err != nil {
		t.Fatal(err)
	}
	meta := marked.Entry.Metadata
	if meta == nil || meta.Type != memory.MarkType || !meta.Forgotten || !marked.Entry.Retracted || len(meta.Sources) != 1 ||
		meta.Sources[0].Quote != "공유기 관리자 주소는 192.168.0.1이야" || meta.Sources[0].Speaker != "owner" ||
		!strings.HasPrefix(marked.Entry.ID, "forget-") || marked.Entry.Workspace != f.workspace {
		t.Fatalf("forget mark: %+v %+v", marked.Entry, meta)
	}
	router := proposed("add", "fact", "fact-router-admin", "workspace", "explicit", "The router admin page is 192.168.0.1.",
		pointAt(said, event, "192.168.0.1"))
	expectStatus(t, f.decide(t, router), "rejected", "forgotten_source")
	if matches := searched(t, f.recordFixture, "공유기"); matchedRun(matches, said) {
		t.Fatalf("raw search returned forgotten words: %+v", matches)
	}

	if retried, err := f.engine.Forget(t.Context(), ask); err != nil || retried.Entry.Revision != marked.Entry.Revision {
		t.Fatalf("a retried forget did not return its receipt: %+v %v", retried, err)
	}
	ask.RequestID = "forget-router-again"
	if _, err := f.engine.Forget(t.Context(), ask); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("the same words were marked twice: %v", err)
	}
	lifted, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: marked.Entry.Key, RequestID: "lift-router",
		ExpectedRevision: marked.Entry.Revision, Restore: true})
	if err != nil || lifted.Entry.Metadata.Forgotten || !lifted.Entry.Retracted {
		t.Fatalf("lift: %+v %v", lifted.Entry, err)
	}
	if matches := searched(t, f.recordFixture, "공유기"); !matchedRun(matches, said) {
		t.Fatalf("a lifted mark still hides its words: %+v", matches)
	}
	expectStatus(t, f.decide(t, router), "adopted", "")
}

func TestForgetRetractThenRestore(t *testing.T) {
	f := newBundleFixture(t)
	push := f.adopt(t, "boundary", "boundary-no-push", "workspace", "푸시하지 마", "푸시하지 마")
	forgot, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: push.Key, RequestID: "forget-push", ExpectedRevision: push.Revision})
	if err != nil {
		t.Fatal(err)
	}
	view := f.memoryRun(t, func(*core.Request) {})
	if len(view.loaded()) != 0 || excludedFor(view.bundles[0].Excluded, "boundary-no-push") != "retracted" {
		t.Fatalf("a forgotten boundary loaded: %v %+v", view.loaded(), view.bundles[0].Excluded)
	}
	stale := core.ForgetRequest{Key: push.Key, RequestID: "restore-push", ExpectedRevision: push.Revision, Restore: true}
	if _, err := f.engine.Forget(t.Context(), stale); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("a stale restore was applied: %v", err)
	}
	stale.ExpectedRevision = forgot.Entry.Revision
	restored, err := f.engine.Forget(t.Context(), stale)
	if err != nil || restored.Entry.Retracted || restored.Entry.Content != "푸시하지 마" || restored.Entry.Metadata.Forgotten ||
		restored.Entry.Metadata.UID != push.Metadata.UID || restored.Entry.Revision <= forgot.Entry.Revision {
		t.Fatalf("restore: %+v %v", restored.Entry, err)
	}
	if view := f.memoryRun(t, func(*core.Request) {}); !slices.Equal(view.loaded(), []string{"boundary-no-push"}) {
		t.Fatalf("a restored boundary did not load: %v", view.loaded())
	}
	history, err := f.engine.Memory.History(push.Key)
	if read, readErr := f.engine.ReadMemory(t.Context(), push.Key); err != nil || len(history) != 3 || readErr != nil || read.RecallStatus != "eligible" {
		t.Fatalf("history %d %v; read %+v %v", len(history), err, read, readErr)
	}
}

func noticeIn(messages []provider.Message) string {
	for _, message := range messages {
		if message.Role == provider.User && strings.HasPrefix(message.Content, core.MemoryNoticeHeader) {
			return message.Content
		}
	}
	return ""
}

func TestForgetTakesEffectWithinTheSession(t *testing.T) {
	f := newForgetFixture(t)
	said, event := f.owner(t, "푸시하지 마")
	push := expectStatus(t, f.decide(t, proposed("add", "boundary", "boundary-no-push", "workspace", "explicit", "푸시하지 마",
		pointAt(said, event, "푸시하지 마"))), "adopted", "")

	run := f.submit(t, func(r *core.Request) { r.Prompt, r.MemoryScope, r.MaxTurns = "hold then search", "workspace", 3 })
	<-f.entered
	result, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: push.Entry.Key, RequestID: "forget-push",
		ExpectedRevision: push.Entry.Revision, NotifyRunID: run.ID})
	if err != nil || result.Notice == nil || result.Notice.Error != "" || result.Notice.Sequence == 0 {
		t.Fatalf("forget notice: %+v %v", result.Notice, err)
	}
	f.gate <- struct{}{}
	notice := noticeIn(<-f.seen)
	if !strings.Contains(notice, `"change":"forgotten"`) || !strings.Contains(notice, `"name":"boundary-no-push"`) ||
		strings.Contains(notice, "푸시하지 마") {
		t.Fatalf("the running run got no notice, or the forgotten text:\n%s", notice)
	}
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	prefixes, notices := 0, 0
	for _, event := range events {
		if event.Prefix != nil {
			prefixes++
			if !strings.Contains(event.Prefix.System, "푸시하지 마") {
				t.Fatal("the running run's prefix changed")
			}
		}
		if event.Kind == "instruction_applied" && strings.HasPrefix(event.Instruction.Text, core.MemoryNoticeHeader) {
			notices++
		}
	}
	if prefixes != 1 || notices != 1 {
		t.Fatalf("prefix events %d, notices %d", prefixes, notices)
	}
	next := f.submit(t, func(r *core.Request) { r.Prompt, r.MemoryScope, r.SessionID = "after", "workspace", run.SessionID })
	if replayed := noticeIn(<-f.seen); replayed != notice {
		t.Fatalf("the session's history did not keep the notice:\n%s", replayed)
	}
	view := viewRun(t, f.engine, next.ID)
	if b := view.bundles[0]; b.Point != core.BundleOwnerChange || excludedFor(b.Excluded, "boundary-no-push") != "retracted" {
		t.Fatalf("the session's next run kept the forgotten boundary: %+v", b)
	}

	deploySaid, deployEvent := f.owner(t, "배포는 make deploy로 해")
	deploy := expectStatus(t, f.decide(t, proposed("add", "decision", "decision-deploy", "workspace", "explicit",
		"Deploys use make deploy.", pointAt(deploySaid, deployEvent, "배포는 make deploy로 해"))), "adopted", "")
	fix, fixEvent := f.owner(t, "배포는 이제 make release야")
	revise := proposed("revise", "decision", "decision-deploy", "workspace", "explicit", "Deploys use make release.",
		pointAt(fix, fixEvent, "배포는 이제 make release야"))
	revise.ExpectedRevision = deploy.Entry.Revision
	extraction := f.extraction(t, revise)
	corrected := f.submit(t, func(r *core.Request) { r.Prompt, r.MemoryScope, r.MaxTurns = "hold then search", "workspace", 3 })
	<-f.entered
	decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction, NotifyRunID: corrected.ID}, core.MemoryAccess{})
	if err != nil || len(decision.Items) != 1 || decision.Items[0].Status != "adopted" || decision.Notice == nil || decision.Notice.Sequence == 0 {
		t.Fatalf("correction: %+v %v", decision, err)
	}
	f.gate <- struct{}{}
	if notice := noticeIn(<-f.seen); !strings.Contains(notice, `"change":"corrected"`) || !strings.Contains(notice, "Deploys use make release.") {
		t.Fatalf("the correction notice:\n%s", notice)
	}
	if final := completed(t, f.engine, corrected.ID); final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
}

func eventOf(t *testing.T, engine *core.Engine, run core.RunID, sequence uint64) core.Event {
	t.Helper()
	return runEvent(t, engine, run, func(e core.Event) bool { return e.Sequence == sequence })
}

func profileHolds(t *testing.T, directory, text string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte(text)) {
			found = append(found, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestEraseMasksTextAndKeepsHashesVerifiable(t *testing.T) {
	f := newBundleFixture(t)
	words := "스테이징 서버 주소는 10.0.3.7이야. 그 서버는 재부팅하지 마"
	said, event := f.owner(t, words)
	factQuote := "스테이징 서버 주소는 10.0.3.7이야"
	fact := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-host", "workspace", "explicit",
		"The staging server is 10.0.3.7.", pointAt(said, event, factQuote))), "adopted", "")
	boundary := expectStatus(t, f.decide(t, proposed("add", "boundary", "boundary-no-reboot", "workspace", "explicit",
		"그 서버는 재부팅하지 마", pointAt(said, event, "그 서버는 재부팅하지 마"))), "adopted", "")
	overlapping := expectStatus(t, f.decide(t, proposed("add", "decision", "decision-no-reboot", "workspace", "explicit",
		"The staging server is never rebooted.", pointAt(said, event, "10.0.3.7이야. 그 서버는 재부팅하지 마"))), "adopted", "")
	saidRun, _, err := f.engine.Status(said)
	if err != nil {
		t.Fatal(err)
	}
	session := func(r *core.Request) { r.SessionID = saidRun.SessionID }
	compacting := f.memoryRun(t, func(r *core.Request) { session(r); r.Compact = true })
	if !slices.ContainsFunc(compactingEvents(t, f.engine, compacting.run.ID), func(e core.Event) bool { return e.Checkpoint != nil }) {
		t.Fatal("the session did not compact over the owner's words")
	}
	if projected := f.memoryRun(t, func(r *core.Request) { r.MemoryQuery = "staging server" }); !slices.Contains(
		projectedIDs(projected), "fact-staging-host") {
		t.Fatalf("the fact never reached a projection: %v", projectedIDs(projected))
	}

	ask := core.EraseRequest{Records: []memory.Key{fact.Entry.Key}}
	scope, err := f.engine.EraseScope(t.Context(), ask)
	if err != nil {
		t.Fatal(err)
	}
	cited := slices.ContainsFunc(scope.Events, func(e core.ErasedEvent) bool {
		return e.RunID == said && e.Sequence == event.Sequence && e.Source
	})
	if len(scope.Records) != 1 || !slices.Equal(scope.Records[0].Revisions, []uint64{fact.Entry.Revision}) || !cited ||
		!slices.Contains(scope.Affected, overlapping.Entry.Key) || slices.Contains(scope.Affected, boundary.Entry.Key) ||
		len(scope.BlockedBy) != 0 || scope.Token == "" || scope.ExpiresAt == nil || len(scope.SHA256) != 64 {
		t.Fatalf("scope: %+v", scope)
	}
	confirm := core.EraseRequest{Records: ask.Records, Token: scope.Token, RequestID: "erase-host"}
	if _, err := f.engine.Erase(t.Context(), confirm); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a confirmation without the owner's input was accepted: %v", err)
	}
	confirm.OwnerInput = &core.OwnerInput{}
	forged := confirm
	forged.Token = "9999999999." + strings.Repeat("0", 64)
	if _, err := f.engine.Erase(t.Context(), forged); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("a forged token confirmed: %v", err)
	}
	f.said(t, "note: The staging server is 10.0.3.7.", nil)
	if _, err := f.engine.Erase(t.Context(), confirm); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("a token for an older scope confirmed: %v", err)
	}
	if fresh, err := f.engine.EraseScope(t.Context(), ask); err != nil || fresh.SHA256 == scope.SHA256 {
		t.Fatalf("the new copy did not change the scope: %v", err)
	} else {
		confirm.Token = fresh.Token
	}
	before, wakeA := f.commits.Drain()
	otherBefore, wakeB := f.secondFeed.Drain()
	if wakeA == wakeB || before[said].Through == 0 || before[said] != otherBefore[said] {
		t.Fatalf("independent feeds before erase: %v, %v", before, otherBefore)
	}
	oldPrefix, err := core.CommittedPrefix(f.engine, said, before[said].Through)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := f.engine.Erase(t.Context(), confirm)
	if err != nil || len(receipt.Records) != 1 || !receipt.Records[0].Erased || receipt.Resealed == 0 || receipt.Events == 0 {
		t.Fatalf("erase: %+v %v", receipt, err)
	}
	invalidated, _ := f.commits.Drain()
	otherInvalidated, _ := f.secondFeed.Drain()
	for _, wake := range []<-chan struct{}{wakeA, wakeB} {
		select {
		case <-wake:
		default:
			t.Fatal("erasure did not wake both consumers")
		}
	}
	for _, id := range []core.RunID{said, compacting.run.ID} {
		if mark := invalidated[id]; !mark.Invalidated || mark.Through != before[id].Through || mark != otherInvalidated[id] {
			t.Fatalf("erasure or checkpoint reseal not visible at the old sequence: %s: %+v -> %+v, %+v", id, before[id], mark, otherInvalidated[id])
		}
	}
	newPrefix, err := core.CommittedPrefix(f.engine, said, oldPrefix.Through)
	if err != nil || oldPrefix.SHA256 == newPrefix.SHA256 {
		t.Fatalf("erasure at the same sequence: %+v -> %+v, %v", oldPrefix, newPrefix, err)
	}
	if again, err := f.engine.Erase(t.Context(), confirm); err != nil || again.Records[0].Revision != receipt.Records[0].Revision {
		t.Fatalf("a retried confirmation did not return its receipt: %+v %v", again, err)
	}
	if held := profileHolds(t, f.directory, "10.0.3.7"); len(held) != 0 {
		t.Fatalf("erased text remains in %v", held)
	}

	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	source := eventOf(t, f.engine, said, event.Sequence)
	length := utf8.RuneCountInString(factQuote)
	if source.Redaction == nil || source.Redaction.SHA256 != fact.Entry.Metadata.Sources[0].SHA256 ||
		source.Message.Content != memory.MaskRange(words, 0, length) ||
		!slices.ContainsFunc(source.Redaction.Fields, func(field core.RedactedField) bool {
			return field.Path == "/message/content" && field.SHA256 == digest(factQuote)
		}) {
		t.Fatalf("the owner's event lost its digest or kept the words: %+v %q", source.Redaction, source.Message.Content)
	}
	for _, key := range []memory.Key{boundary.Entry.Key, overlapping.Entry.Key} {
		if read, err := f.engine.ReadMemory(t.Context(), key); err != nil || read.RecallStatus != "eligible" {
			t.Fatalf("%s no longer verifies: %+v %v", key.ID, read, err)
		}
	}
	if read, _ := f.engine.ReadMemory(t.Context(), overlapping.Entry.Key); !strings.HasSuffix(read.Metadata.Sources[0].Quote, ". 그 서버는 재부팅하지 마") ||
		!strings.Contains(read.Metadata.Sources[0].Quote, "*") {
		t.Fatalf("the overlapping quote was not re-sliced: %q", read.Metadata.Sources[0].Quote)
	}
	if read, err := f.engine.ReadMemory(t.Context(), fact.Entry.Key); err != nil || !read.Erased || !read.Retracted {
		t.Fatalf("the erased record: %+v %v", read, err)
	}

	f.memoryRun(t, session)
	expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-host", "workspace", "explicit",
		"The staging server is known.", pointAt(said, event, "그 서버는"))), "rejected", "erased")
	if _, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: fact.Entry.Key, RequestID: "forget-late",
		ExpectedRevision: receipt.Records[0].Revision}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("an erased record was forgotten again: %v", err)
	}
}

func compactingEvents(t *testing.T, engine *core.Engine, run core.RunID) []core.Event {
	t.Helper()
	_, events, _, err := engine.Snapshot(run, 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func projectedIDs(view memoryView) []string {
	if view.projection == nil {
		return nil
	}
	return projected(view)
}
