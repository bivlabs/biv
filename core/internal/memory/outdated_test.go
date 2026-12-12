package memory_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

var outdatedSaid = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

func outdatedMeta(state string) *memory.Metadata {
	return &memory.Metadata{V: memory.TypedVersion, Type: "fact", UID: "m-" + strings.Repeat("a", 20), Kind: "observed",
		State: state, Reason: "Seen in the project", Sources: []memory.Source{{Workspace: "/work", RunID: "run-1", Sequence: 2,
			SHA256: strings.Repeat("a", 64), Speaker: "tool"}}}
}

func outdatedRecord(revision uint64, state string, retract bool) memory.Record {
	change := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: "/work", ID: "fact-port"}, Retract: retract,
		Content: "The service port is " + strings.Repeat("8", int(revision)) + ".", Metadata: outdatedMeta(state)}
	if retract {
		change.Content = ""
	}
	return memory.Record{Revision: revision, Change: change, Time: outdatedSaid.Add(time.Duration(revision) * time.Hour)}
}

func outdatedHistory(steps ...string) []memory.Record {
	history := make([]memory.Record, len(steps))
	for i, step := range steps {
		history[i] = outdatedRecord(uint64(i+1), strings.TrimPrefix(step, "retract-"), strings.HasPrefix(step, "retract-"))
	}
	return history
}

func TestNewerNoteMarksOnlyAContradictedActiveNote(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []string
		prior uint64
	}{
		{"contradicted", []string{"active", "unresolved"}, 1},
		{"contradicted-twice", []string{"active", "unresolved", "unresolved"}, 1},
		{"after-an-update", []string{"active", "active", "unresolved"}, 2},
		{"lone-unresolved", []string{"unresolved"}, 0},
		{"updated", []string{"active", "active"}, 0},
		{"updated-after-contradiction", []string{"active", "unresolved", "active"}, 0},
		{"withdrawn-between", []string{"active", "retract-active", "unresolved"}, 0},
		{"held-before", []string{"held", "unresolved"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior, ok := memory.NewerNote(outdatedHistory(tc.steps...))
			if ok != (tc.prior != 0) || ok && prior.Revision != tc.prior {
				t.Fatalf("newer note %t at revision %d, want revision %d", ok, prior.Revision, tc.prior)
			}
		})
	}
	untyped := outdatedHistory("active", "unresolved")
	untyped[0].Change.Metadata.V = 0
	if _, ok := memory.NewerNote(untyped); ok {
		t.Fatal("an untyped revision marked the note")
	}
}

func TestKeepChangeKeepsTheNoteTheOwnerSaw(t *testing.T) {
	at := outdatedSaid.Add(48 * time.Hour)
	history := outdatedHistory("active", "unresolved")
	current := memory.Entry{Key: history[1].Change.Key, Revision: 2, Content: history[1].Change.Content,
		Metadata: history[1].Change.Metadata.Clone(), UpdatedAt: history[1].Time}
	back, err := memory.KeepChange(current, history, at)
	if err != nil || back.ExpectedRevision != 2 || back.Content != history[0].Change.Content || back.Metadata.State != "active" ||
		back.Metadata.KeptAt == nil || !back.Metadata.KeptAt.Equal(at) || back.Retract {
		t.Fatalf("keep against a newer note %+v: %v", back, err)
	}
	if history[0].Change.Metadata.KeptAt != nil {
		t.Fatal("the keep changed the recorded revision's metadata")
	}
	same := current
	same.Metadata = outdatedMeta("active")
	kept, err := memory.KeepChange(same, outdatedHistory("active"), at)
	if err != nil || kept.Content != same.Content || kept.Metadata.KeptAt == nil || kept.Metadata.State != "active" {
		t.Fatalf("keep of a changed file's note %+v: %v", kept, err)
	}
	same.Retracted = true
	if _, err := memory.KeepChange(same, outdatedHistory("active"), at); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("keeping a withdrawn note: %v", err)
	}
}

func TestKeptAtIsTypedAndOnlyCoversEarlierFileChanges(t *testing.T) {
	kept := outdatedSaid
	typed := outdatedMeta("active")
	typed.KeptAt = &kept
	if err := typed.Validate(); err != nil {
		t.Fatalf("a kept typed record: %v", err)
	}
	zero := outdatedMeta("active")
	zero.KeptAt = new(time.Time)
	untyped := &memory.Metadata{Kind: "observed", State: "active", Reason: "Seen", KeptAt: &kept,
		Sources: []memory.Source{{Workspace: "/work", RunID: "run-1", Sequence: 2, SHA256: strings.Repeat("a", 64)}}}
	untyped.KeptAt = nil
	if err := untyped.Validate(); err != nil {
		t.Fatalf("the untyped fixture is invalid without kept_at: %v", err)
	}
	untyped.KeptAt = &kept
	for name, meta := range map[string]*memory.Metadata{"zero": zero, "untyped": untyped} {
		if err := meta.Validate(); !errors.Is(err, memory.ErrInvalid) {
			t.Fatalf("%s kept_at accepted: %v", name, err)
		}
	}
	for _, tc := range []struct {
		name     string
		meta     *memory.Metadata
		modified time.Time
		kept     bool
	}{
		{"never-kept", outdatedMeta("active"), kept.Add(-time.Hour), false},
		{"changed-before-keep", typed, kept.Add(-time.Hour), true},
		{"changed-at-keep", typed, kept, true},
		{"changed-after-keep", typed, kept.Add(time.Hour), false},
		{"gone-after-keep", typed, time.Time{}, true},
		{"gone-never-kept", outdatedMeta("active"), time.Time{}, false},
	} {
		if got := memory.FileMarkKept(tc.meta, tc.modified); got != tc.kept {
			t.Fatalf("%s: kept %t", tc.name, got)
		}
	}
}

func TestOutdatedProjectionNoteOnlyWithAMark(t *testing.T) {
	entries := []memory.Entry{{Key: memory.Key{Scope: "user", ID: "fact-a"}}, {Key: memory.Key{Scope: "user", ID: "fact-b"}}}
	if note := memory.OutdatedProjectionNote(entries); note != "" {
		t.Fatalf("unmarked projection carries %q", note)
	}
	entries[1].Outdated = memory.OutdatedFileGone
	if memory.OutdatedProjectionNote(entries) == "" || memory.OutdatedProjectionNote(nil) != "" {
		t.Fatal("a marked projection carries no note")
	}
}
