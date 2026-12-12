package service_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestMemoryListMarksANoteANewerOneContradictsAndKeepsIt(t *testing.T) {
	f := newMemoryLife(t, true)
	r, seq := f.turnIn(t, f.thread, "Remember short paragraphs")
	_, source := f.save(t, r, seq, "preference-wording", "short paragraphs")
	outdatedFact := func(uid, state string) *memory.Metadata {
		return &memory.Metadata{V: memory.TypedVersion, Type: "fact", UID: "m-" + strings.Repeat(uid, 20), Kind: "explicit",
			State: state, Reason: "Said by the owner", Sources: []memory.Source{source}}
	}
	paragraphs := memory.Key{Scope: "user", ID: "fact-paragraphs"}
	said := f.apply(t, r, memory.Change{Key: paragraphs, RequestID: "said", Content: "The owner writes short paragraphs.",
		Metadata: outdatedFact("g", "active")})
	newer := f.apply(t, r, memory.Change{Key: paragraphs, RequestID: "newer", ExpectedRevision: said.Revision,
		Content: "The owner writes long paragraphs.", Metadata: outdatedFact("g", "unresolved")})
	f.apply(t, r, memory.Change{Key: memory.Key{Scope: "user", ID: "fact-tables"}, RequestID: "tables",
		Content: "The owner likes tables.", Metadata: outdatedFact("h", "active")})

	l, _ := f.turnIn(t, f.thread, listPrompt)
	ledger := func() uint64 {
		t.Helper()
		snapshot, err := f.s.Engine.Memory.Search(memory.Query{Scope: "user", IncludeRetracted: true, IncludeInactive: true})
		if err != nil {
			t.Fatal(err)
		}
		return snapshot.Revision
	}
	listed := func() map[string]p.MemoryControlNote {
		t.Helper()
		before := ledger()
		got, err := f.m.Remembered(f.tctx, f.task, listRef(l))
		if err != nil {
			t.Fatal(err)
		}
		if after := ledger(); after != before {
			t.Fatalf("reading the list wrote memory: revision %d -> %d", before, after)
		}
		notes := map[string]p.MemoryControlNote{}
		for _, n := range got.Notes {
			notes[n.ID] = n
		}
		return notes
	}
	notes := listed()
	marked := notes["fact-paragraphs"]
	if marked.Outdated != memory.OutdatedNewerNote || marked.Content != said.Content || marked.Newer != newer.Content ||
		marked.Revision != newer.Revision || marked.File != "" || marked.Origin != "said" || marked.Since == nil || !marked.Since.Equal(said.UpdatedAt) {
		t.Fatalf("contradicted note %+v", marked)
	}
	for _, id := range []string{"fact-tables", "preference-wording"} {
		if n, ok := notes[id]; !ok || n.Outdated != "" || n.Newer != "" {
			t.Fatalf("unrelated note %s marked: %+v", id, n)
		}
	}

	keep := p.MemoryControlForget{MemoryControlRef: noteRef(l, marked), ID: marked.ID, ExpectedRevision: marked.Revision}
	kept, err := f.m.Keep(f.tctx, f.task, keep)
	if err != nil || kept.Content != said.Content || kept.Revision <= newer.Revision || kept.Forgotten {
		t.Fatalf("keep %+v: %v", kept, err)
	}
	entry, err := f.s.Engine.Memory.Get(paragraphs)
	if err != nil || entry.Metadata.State != "active" || entry.Metadata.KeptAt == nil || entry.Origin.Kind != "owner" {
		t.Fatalf("kept record %+v: %v", entry, err)
	}
	if again, err := f.m.Keep(f.tctx, f.task, keep); err != nil || again.Revision != kept.Revision {
		t.Fatalf("retried keep %+v: %v", again, err)
	}
	if n := listed()["fact-paragraphs"]; n.Outdated != "" || n.Content != said.Content || n.Revision != kept.Revision {
		t.Fatalf("the mark stayed after the keep: %+v", n)
	}

	tables := notes["fact-tables"]
	for name, q := range map[string]p.MemoryControlForget{
		"unmarked": {MemoryControlRef: noteRef(l, tables), ID: tables.ID, ExpectedRevision: tables.Revision},
		"stale":    {MemoryControlRef: noteRef(l, marked), ID: marked.ID, ExpectedRevision: said.Revision},
	} {
		if _, err := f.m.Keep(f.tctx, f.task, q); !errors.Is(err, core.ErrConflict) {
			t.Fatalf("%s keep: %v", name, err)
		}
	}
	other := service.WithAttendanceConnection(t.Context(), f.task)
	service.EnablePairing(other, nil)
	if _, err := f.m.Keep(other, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, marked), ID: marked.ID, ExpectedRevision: kept.Revision}); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("keep from another connection: %v", err)
	}
	_, events, _, err := f.s.Engine.Snapshot(l.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if strings.HasPrefix(event.Kind, "question_") || strings.HasPrefix(event.Kind, "approval_") {
			t.Fatalf("the list asked the person: %s", event.Kind)
		}
	}
}
