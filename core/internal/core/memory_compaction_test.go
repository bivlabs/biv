package core_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func gated(message provider.Message) bool {
	return message.Role == provider.User && strings.HasPrefix(message.Content, "Decision-point memory (gate ")
}

func (f *bundleFixture) requests() []provider.Input {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.Input(nil), f.inputs...)
}

func (f *bundleFixture) compacted(t *testing.T, session core.SessionID, prompt string) (memoryView, core.Event) {
	t.Helper()
	view := f.memoryRun(t, func(r *core.Request) { r.SessionID, r.Compact, r.Prompt, r.MaxTurns = session, true, prompt, 4 })
	gate, ok := firstKind(runEvents(t, f.engine, view.run.ID), "memory_gate")
	if !ok || gate.Message == nil {
		t.Fatalf("run %s journaled no restatement", view.run.ID)
	}
	return view, gate
}

func firstKind(events []core.Event, kind string) (core.Event, bool) {
	for _, event := range events {
		if event.Kind == kind {
			return event, true
		}
	}
	return core.Event{}, false
}

func TestMemoryCompactionRefreshesBundleAndRestatesIntentOnce(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	f.adopt(t, "intent", "intent-memory-scope", "workspace", "Biv memory is designed for Biv alone.", "사푀르 독립으로 바라봐줘")
	first := f.memoryRun(t, func(*core.Request) {})
	f.adopt(t, "boundary", "boundary-no-push", "user", "푸시하지 마", "푸시하지 마")
	if err := os.WriteFile(filepath.Join(f.workspace, "notes.txt"), []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	before := len(f.requests())
	view, _ := f.compacted(t, first.run.SessionID, "read notes.txt")
	if len(view.bundles) != 2 || view.bundles[0].Point != core.BundleReused || view.bundles[1].Point != core.BundleCompaction ||
		len(view.bundles[1].Entries) != 3 {
		t.Fatalf("compaction did not refresh the bundle: %+v", view.bundles)
	}

	events := runEvents(t, f.engine, view.run.ID)
	sequence := map[string]uint64{}
	for _, event := range events {
		if _, seen := sequence[event.Kind]; !seen {
			sequence[event.Kind] = event.Sequence
		}
	}
	notice, ok := firstKind(events, "memory_compaction")
	if !ok || notice.RunID != view.run.ID || notice.Compaction == nil || notice.Compaction.SessionID != first.run.SessionID ||
		notice.Compaction.Reason != "requested" || notice.Compaction.Turn != 1 {
		t.Fatalf("compaction notice: %+v", notice)
	}
	gate, ok := firstKind(events, "memory_gate")
	if !ok || gate.Gate == nil || gate.Gate.Point != "after_compaction" || gate.Gate.Text != "" || gate.Message == nil ||
		len(gate.Gate.ProjectIntents) != 1 || !gate.Gate.ProjectIntents[0].InPrefix || len(gate.Gate.Boundaries) != 2 {
		t.Fatalf("gate record: %+v", gate)
	}
	if !(sequence["memory_compaction"] < sequence["compaction_started"] && sequence["compaction_started"] < sequence["context_compacted"] &&
		sequence["context_compacted"] < sequence["memory_gate"] && sequence["memory_gate"] < sequence["model_request"]) {
		t.Fatalf("event order: %v", sequence)
	}
	var refreshed uint64
	for _, event := range events {
		if event.Bundle != nil && event.Bundle.Point == core.BundleCompaction {
			refreshed = event.Sequence
		}
	}
	if refreshed < sequence["context_compacted"] || refreshed > sequence["memory_gate"] {
		t.Fatalf("the bundle was not rebuilt between the compaction and the restatement: %d %v", refreshed, sequence)
	}
	count := 0
	for _, event := range events {
		if event.Kind == "memory_gate" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d restatements journaled", count)
	}

	requests := f.requests()[before:]
	if len(requests) != 2 {
		t.Fatalf("%d model requests", len(requests))
	}
	text := gate.Message.Content
	if last := requests[0].Messages[len(requests[0].Messages)-1]; !gated(last) || last.Content != text {
		t.Fatalf("the first request after compaction lacks the restatement: %+v", last)
	}
	if !strings.Contains(text, "푸시하지 마") || !strings.Contains(text, "\"in_prefix\":true") || strings.Contains(text, "사푀르 독립으로") {
		t.Fatalf("restatement:\n%s", text)
	}
	for i, input := range requests {
		restated := 0
		for _, message := range input.Messages {
			if gated(message) {
				restated++
			}
		}
		if restated != 1 {
			t.Fatalf("request %d carries %d restatements", i+1, restated)
		}
		if input.System != view.system || strings.Contains(input.System, "Decision-point memory") || !strings.Contains(input.System, "푸시하지 마") {
			t.Fatalf("request %d prefix is not the refreshed one", i+1)
		}
	}
}

func TestMemoryCompactionLeavesRunsWithoutMemoryUnchanged(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	first := f.submit(t, func(r *core.Request) { r.Prompt = "continue" })
	if final := completed(t, f.engine, first.ID); final.State != core.Completed {
		t.Fatalf("first run ended %s: %s", final.State, final.Error)
	}
	before := len(f.requests())
	run := f.submit(t, func(r *core.Request) { r.Prompt, r.Compact, r.SessionID = "continue", true, first.SessionID })
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
	events := runEvents(t, f.engine, run.ID)
	if _, ok := firstKind(events, "context_compacted"); !ok {
		t.Fatal("the run did not compact")
	}
	for _, kind := range []string{"memory_compaction", "memory_gate", "memory_bundle"} {
		if _, ok := firstKind(events, kind); ok {
			t.Fatalf("a run without memory journaled %s", kind)
		}
	}
	for _, input := range f.requests()[before:] {
		if last := input.Messages[len(input.Messages)-1]; gated(last) || strings.Contains(input.System, "Photos") {
			t.Fatalf("a run without memory received memory: %+v", last)
		}
	}
}

func TestMemoryCompactionGateIsNotASource(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	first := f.memoryRun(t, func(*core.Request) {})
	view, gate := f.compacted(t, first.run.SessionID, "continue")
	item := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-gate-echo", "workspace", "observed",
		"Decision-point memory restates the owner's records.", pointAt(view.run.ID, gate, "Decision-point memory"))),
		"rejected", "source_unavailable")
	if !strings.Contains(item.Detail, "a memory restatement is not a source") {
		t.Fatalf("rejection detail: %+v", item)
	}
}

func TestMemoryCompactionGateStaysOutOfConversationRecall(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	first := f.memoryRun(t, func(*core.Request) {})
	view, gate := f.compacted(t, first.run.SessionID, "continue")
	if matches := searched(t, f.recordFixture, "Decision-point memory"); matchedRun(matches, view.run.ID) {
		t.Fatalf("raw search returned the restatement: %+v", matches)
	}
	if matches := searched(t, f.recordFixture, "continue"); !matchedRun(matches, view.run.ID) {
		t.Fatalf("raw search lost the run's own prompt: %+v", matches)
	}
	call := func(tool string, arguments string) provider.Message {
		t.Helper()
		reader := f.submit(t, func(r *core.Request) {
			r.Prompt, r.MemoryScope, r.MaxTurns = "call "+tool+" "+arguments, "workspace", 2
		})
		if final := completed(t, f.engine, reader.ID); final.State != core.Completed {
			t.Fatalf("reader ended %s: %s", final.State, final.Error)
		}
		return *runEvent(t, f.engine, reader.ID, func(e core.Event) bool {
			return e.Message != nil && e.Message.Role == provider.ToolRole
		}).Message
	}
	if found := call("conversation_search", `{"query":"Decision-point memory"}`); found.IsError || strings.Contains(found.Content, string(view.run.ID)) {
		t.Fatalf("conversation_search returned the restatement: %+v", found)
	}
	exact := call("conversation_read", fmt.Sprintf(`{"run_id":%q,"sequence":%d}`, view.run.ID, gate.Sequence))
	if !exact.IsError || strings.Contains(exact.Content, "Decision-point") {
		t.Fatalf("conversation_read returned the restatement: %+v", exact)
	}
	around := call("conversation_read", fmt.Sprintf(`{"run_id":%q,"sequence":%d,"before":4,"after":4}`, view.run.ID, gate.Sequence-1))
	if around.IsError || !strings.Contains(around.Content, `"kind":"memory_bundle"`) || strings.Contains(around.Content, "Decision-point") {
		t.Fatalf("conversation_read neighbors: %+v", around)
	}
}
