package service_test

import (
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	p "github.com/bivlabs/biv/core/protocol"
)

func learnedWordsRule(t *testing.T) (correctionLife, core.Run, p.MemoryControlNote) {
	t.Helper()
	f := newCorrectionLife(t)
	f.turn(t, correctionPrompt, p.InputTyped)
	f.turnIn(t, f.newThread(t), correctionNewer)
	third, _ := f.turnIn(t, f.newThread(t), listPrompt)
	note, listed := f.correctionListed(t, third)
	if !listed {
		t.Fatal("the learned rule is not listed")
	}
	return f, third, note
}

func TestLearnedRuleListedInThePersonsNewestWords(t *testing.T) {
	f, _, note := learnedWordsRule(t)
	if note.Content != correctionLatest || !slices.Equal(note.Evidence, []string{correctionQuote}) {
		t.Fatalf("listed %q with evidence %q", note.Content, note.Evidence)
	}
	entry, ok := f.correctionEntry(t, memory.Key{Scope: "workspace", Workspace: f.ws, ID: correctionID})
	if !ok || entry.Content != correctionLatest || entry.Metadata.Detail != correctionRule || !entry.Metadata.Presumed() {
		t.Fatalf("stored %+v", entry)
	}
}

func TestLearnedRuleForgottenInThePersonsWords(t *testing.T) {
	f, third, note := learnedWordsRule(t)
	forgot, err := f.m.Forget(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(third, note), ID: note.ID, ExpectedRevision: note.Revision})
	if err != nil || !forgot.Forgotten {
		t.Fatalf("forget %+v: %v", forgot, err)
	}
	after, listed := f.correctionListed(t, third)
	if !listed || !after.Forgotten || after.Content != correctionLatest {
		t.Fatalf("forgotten row %v %+v", listed, after)
	}
}
