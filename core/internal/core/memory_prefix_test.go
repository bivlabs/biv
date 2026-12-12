package core

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestContextMemoryProofRemovesOnlyItsExactUTF8Span(t *testing.T) {
	prefix := memoryPrefix("same \uae30\uc5b5 same", nil, len("same "), len("same \uae30\uc5b5"), "owner")
	got, err := (&Engine{}).memorylessPrefix(*prefix)
	if err != nil || got != "same  same" {
		t.Fatalf("exact reference removal: %q %v", got, err)
	}
	for _, mutate := range []func(*ContextMemorySpan){
		func(s *ContextMemorySpan) { s.Start = -1 },
		func(s *ContextMemorySpan) { s.End = len(prefix.System) + 1 },
		func(s *ContextMemorySpan) { s.Start++ },
		func(s *ContextMemorySpan) { s.End-- },
		func(s *ContextMemorySpan) { s.SHA256 = "wrong" },
	} {
		bad := *prefix
		proof := *prefix.Memory
		bad.Memory = &proof
		mutate(&proof)
		_, err := replayHistory([]historyRun{{run: Run{ID: "owner"}, events: []Event{{Kind: "context_prefix", Prefix: &bad}}}}, false)
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid present proof fell back to legacy: %+v %v", proof, err)
		}
	}
}

func TestContextMemoryProofSurvivesFullErasureByteChanges(t *testing.T) {
	run := Run{ID: "erase-prefix", Request: Request{Workspace: t.TempDir()}}
	lead := "\uae30 "
	prefix := memoryPrefix(lead+"reference suffix", nil, len(lead), len(lead+"reference"), run.ID)
	j := aarJournal(t, run, Event{Kind: "context_prefix", Prefix: prefix})
	if err := j.redact("erase-proof", []ErasedEvent{{RunID: run.ID, Sequence: 2, Fields: []ErasedRange{
		{Path: "/prefix/system", Start: 0, End: 1},
		{Path: "/prefix/system", Start: 2, End: 11},
	}}}); err != nil {
		t.Fatal(err)
	}
	j.mu.Lock()
	event, err := j.eventLocked(2)
	j.mu.Unlock()
	if err != nil || event.Prefix == nil || event.Redaction == nil ||
		!slices.Contains(event.Redaction.Resealed, "/prefix/memory") {
		t.Fatalf("erasure lost its derived-proof receipt: %+v %v", event.Redaction, err)
	}
	if got, err := (&Engine{}).memorylessPrefix(*event.Prefix); err != nil || got != "*  suffix" {
		t.Fatalf("masked prefix no longer verifies or removes its original span: %q %v", got, err)
	}
	if _, err := replayHistory([]historyRun{{run: run, journal: j, through: 2}}, false); err != nil {
		t.Fatalf("erasure made conversation history unreadable: %v", err)
	}
}

func TestContextMemoryProofAloneDoesNotChangeTheModelPrefix(t *testing.T) {
	run := Run{ID: "prefix", Request: Request{Workspace: t.TempDir()}}
	j := aarJournal(t, run)
	state := contextState{prefix: memoryPrefix("unchanged", nil, 0, 0, run.ID), compacted: true, cut: 1,
		messages: []provider.Message{{Role: provider.User, Content: "history"}, {Role: provider.User, Content: "next"}}}
	err := (&Engine{}).prepareContext(context.Background(), j, run.Request, nil, provider.Input{System: "unchanged"}, &state, 1)
	if err != nil {
		t.Fatalf("proof metadata forced a compaction or hold: %v", err)
	}
	j.mu.Lock()
	event, readErr := j.eventLocked(j.run.Sequence)
	j.mu.Unlock()
	if readErr != nil || event.Context == nil || event.Context.Decision != "continue" || event.Context.Reason != "" {
		t.Fatalf("metadata-only prefix change: %+v %v", event.Context, readErr)
	}
}
