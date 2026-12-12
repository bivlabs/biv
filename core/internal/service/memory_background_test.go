package service_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

type backgroundMemoryReply struct{ turnFixture }

func (backgroundMemoryReply) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	text := in.Messages[len(in.Messages)-1].Content
	if strings.HasPrefix(text, "{") {
		return provider.Turn{Text: text}, nil
	}
	return provider.Turn{Text: "Done."}, nil
}

func backgroundMemoryDecision(t *testing.T, f *memoryLife, id string, source core.Run, seq uint64, changes ...memory.ExtractionChange) []core.MemoryDecisionItem {
	t.Helper()
	data, err := json.Marshal(map[string]any{"version": 2, "changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	q := core.Request{RequestID: "memory-extract-" + id, Workspace: f.ws, Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture",
		Prompt: string(data), Mode: "plan", MaxTurns: 1, MemoryExtraction: &core.MemoryExtraction{SessionID: source.SessionID,
			Sources: []core.MemoryEventReference{{RunID: source.ID, Sequence: seq}}}}
	r, err := f.s.Engine.Submit(f.tctx, q)
	if err != nil {
		t.Fatal(err)
	}
	f.awaitTurn(t, r.ID, q.Prompt)
	decision, err := f.s.Engine.DecideMemory(f.tctx, core.MemoryDecisionRequest{RunID: r.ID, IdentityBaseline: "I am Biv."}, core.MemoryAccess{Owner: true})
	if err != nil || len(decision.Items) != len(changes) {
		t.Fatalf("decision: %+v, %v", decision, err)
	}
	return decision.Items
}

func TestBackgroundMemoryPresumptionExceptions(t *testing.T) {
	for _, scenario := range []string{"held-removal", "active-removal", "active-revision", "active-agreement"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			f := memoryLifeWithBackend(t, true, backgroundMemoryReply{})
			r, seq := f.turnIn(t, f.thread, "Tables are easier to read.")
			cite := func() []memory.ExtractionSource {
				return []memory.ExtractionSource{{RunID: string(r.ID), Sequence: seq, End: len(r.Request.Prompt)}}
			}
			c := memory.ExtractionChange{Op: "add", Name: "preference-tables", Type: "preference", Scope: "workspace", Kind: "inferred",
				Content: "Tables are preferred.", Reason: "A recurring preference.", Sources: cite()}
			apply := func(id, status, reason string) core.MemoryDecisionItem {
				t.Helper()
				item := backgroundMemoryDecision(t, f, id, r, seq, c)[0]
				if item.Status != status || item.Reason != reason || (item.Entry == nil) != (status == "rejected") {
					t.Fatalf("%s: status=%s reason=%s, want %s %s", id, item.Status, item.Reason, status, reason)
				}
				return item
			}
			prior := apply("held", "held", "").Entry
			if scenario != "held-removal" {
				r, seq = f.turnIn(t, f.newThread(t), "That table helped again.")
				c.Op, c.ExpectedRevision, c.Sources = "revise", prior.Revision, cite()
				active := apply("confirm", "adopted", "")
				if active.Presumed == nil || len(active.Presumed.Sessions) != 2 {
					t.Fatal(active)
				}
				prior = active.Entry
			}
			c.Op, c.Content, c.ExpectedRevision, c.Kind = "retract", "", prior.Revision, "explicit"
			apply("old-evidence", "rejected", "background_note_change")
			if scenario == "active-agreement" {
				r, seq = f.turnIn(t, f.newThread(t), "Right, I prefer tables.")
				c.Op, c.Kind, c.Content, c.Sources = "revise", "explicit", r.Request.Prompt, cite()
				if own := apply("agreed", "adopted", "").Entry; own.Metadata.State != "active" || own.Metadata.Kind != "explicit" ||
					own.Metadata.Presumption != nil || own.Content != c.Content {
					t.Fatalf("agreement: %+v", own)
				}
				return
			}
			r, seq = f.turnIn(t, f.newThread(t), "Prose works better for me.")
			c.Sources = cite()
			if scenario == "active-revision" {
				c.Op, c.Kind, c.Content = "revise", "inferred", "Prose is preferred."
				apply("changed", "unresolved", "")
				return
			}
			if !apply("remove", "adopted", "").Entry.Retracted {
				t.Fatal("presumption still present")
			}
			blocked, err := f.s.Engine.Memory.Contradicted()
			if err != nil || len(blocked) != len(prior.Metadata.Sources) {
				t.Fatalf("blocked evidence: %v, %v", blocked, err)
			}
		})
	}
}

func TestBackgroundMemoryHeldHabitRevision(t *testing.T) {
	for _, kind := range []string{"explicit", "observed"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			f := memoryLifeWithBackend(t, true, backgroundMemoryReply{})
			r, seq := f.turnIn(t, f.thread, "That table helped.")
			cite := func() []memory.ExtractionSource {
				return []memory.ExtractionSource{{RunID: string(r.ID), Sequence: seq, End: len(r.Request.Prompt)}}
			}
			c := memory.ExtractionChange{Op: "add", Name: "preference-tables", Type: "preference", Scope: "workspace", Kind: "inferred",
				Content: "Tables are preferred.", Reason: "A recurring preference.", Sources: cite()}
			held := backgroundMemoryDecision(t, f, "held", r, seq, c)[0]
			if held.Status != "held" || held.Entry == nil || held.Entry.Metadata.Presumption == nil {
				t.Fatal(held)
			}
			r, seq = f.turnIn(t, f.newThread(t), "I prefer tables.")
			c.Op, c.ExpectedRevision, c.Kind, c.Content, c.Sources = "revise", held.Entry.Revision, kind, r.Request.Prompt, cite()
			item := backgroundMemoryDecision(t, f, "revised", r, seq, c)[0]
			status, state := "unresolved", "unresolved"
			if kind == "explicit" {
				status, state = "adopted", "active"
			}
			if item.Status != status || item.Entry == nil || item.Entry.Metadata.State != state || item.Entry.Metadata.Kind != kind || item.Entry.Content != c.Content || item.Entry.Metadata.Presumption != nil {
				t.Fatalf("%s: status=%s entry=%+v, want %s/%s", kind, item.Status, item.Entry, status, state)
			}
			next, _ := f.turnIn(t, f.newThread(t), "Show the results.")
			_, events, _, err := f.s.Engine.Snapshot(next.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range events {
				if ev.Kind != "memory_bundle" || ev.Bundle == nil {
					continue
				}
				for _, entry := range ev.Bundle.Entries {
					if entry.Key == held.Entry.Key {
						if kind != "explicit" || entry.Revision != item.Entry.Revision {
							t.Fatalf("unexpected recalled entry: %+v", entry)
						}
						return
					}
				}
				if kind == "observed" {
					return
				}
			}
			t.Fatalf("next turn did not record the expected bundle for %s", kind)
		})
	}
}

func TestBackgroundMemoryLeavesListedWordsForThePerson(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f := memoryLifeWithBackend(t, true, backgroundMemoryReply{})
	first, seq := f.turnIn(t, f.thread, "Short answers suit me.")
	source := func(r core.Run, seq uint64) []memory.ExtractionSource {
		return []memory.ExtractionSource{{RunID: string(r.ID), Sequence: seq, End: len([]rune(r.Request.Prompt))}}
	}
	pref := memory.ExtractionChange{Op: "add", Type: "preference", Scope: "workspace", Name: "preference-length", Kind: "explicit",
		Content: first.Request.Prompt, Sources: source(first, seq), Reason: "A lasting preference."}
	other := pref
	other.Name = "preference-style"
	identity := pref
	identity.Type, identity.Scope, identity.Name, identity.Content, identity.Detail = "identity", "user", "identity-self", "Biv is concise.", "I am concise."
	added := backgroundMemoryDecision(t, f, "new", first, seq, pref, other, identity)
	for _, a := range added {
		if a.Status != "adopted" || a.Entry == nil {
			t.Fatal(a)
		}
	}
	later, seq := f.turnIn(t, f.thread, "Detailed answers suit me.")
	pref.Op, pref.ExpectedRevision, pref.Content, pref.Sources = "revise", added[0].Entry.Revision, later.Request.Prompt, source(later, seq)
	identity.Op, identity.ExpectedRevision, identity.Content, identity.Detail, identity.Sources = "revise", added[2].Entry.Revision, "Biv explains details.", "I explain details.", pref.Sources
	retract, merge := identity, pref
	retract.Op, retract.Content, retract.Detail = "retract", "", ""
	merge.Op, merge.Merge = "merge", []memory.ExtractionTarget{{Name: other.Name, ExpectedRevision: added[1].Entry.Revision}}
	for _, item := range backgroundMemoryDecision(t, f, "remove", later, seq, retract, merge) {
		if item.Status != "rejected" || item.Reason != "background_note_change" || item.Entry != nil {
			t.Errorf("%s: status=%s reason=%s", item.Op, item.Status, item.Reason)
		}
	}
	for _, a := range added {
		history, err := f.s.Engine.Memory.History(a.Entry.Key)
		if err != nil || len(history) != 1 || history[0].Revision != a.Entry.Revision {
			t.Fatalf("refusal wrote %s: revisions=%d, %v", a.Entry.ID, len(history), err)
		}
	}
	revised := backgroundMemoryDecision(t, f, "newer", later, seq, pref, identity)
	for _, item := range revised {
		if item.Status != "unresolved" || item.Entry == nil || item.Entry.Metadata.State != "unresolved" {
			t.Fatalf("%s: status=%s reason=%s", item.Key.ID, item.Status, item.Reason)
		}
	}
	l, _ := f.turnIn(t, f.thread, listPrompt)
	list, err := f.m.Remembered(f.tctx, f.task, listRef(l))
	if err != nil || len(list.Notes) != len(added) {
		t.Fatalf("list: %+v, %v", list, err)
	}
	for _, n := range list.Notes {
		switch n.ID {
		case pref.Name, identity.Name:
			old, newer := added[0].Entry, revised[0].Entry
			if n.ID == identity.Name {
				old, newer = added[2].Entry, revised[1].Entry
			}
			if n.Content != old.Content || n.Newer != newer.Content || n.Revision != newer.Revision || n.Outdated != memory.OutdatedNewerNote {
				t.Fatal(n)
			}
		case other.Name:
			if n.Outdated != "" || n.Revision != added[1].Entry.Revision {
				t.Fatal(n)
			}
		default:
			t.Fatal(n.ID)
		}
	}
}
