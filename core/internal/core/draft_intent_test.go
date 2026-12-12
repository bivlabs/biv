package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSavedDraftAndFollowUpKeepTheSameExactIntent(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	var refs []intents.Reference
	for _, id := range []string{"intent-a", "intent-b"} {
		record, err := engine.Intents.Apply(t.Context(), intents.Change{ID: id,
			Workspace: input.Workspace, RequestID: "create",
			Document: json.RawMessage(`{"version":1,"original":{"text":"A task"},"caller":{"kind":"human"}}`)})
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, record.Reference())
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	key := core.QueueKey{Workspace: input.Workspace, SessionID: run.SessionID}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "pause", Action: "pause"})
	draftKey := drafts.Key{Workspace: input.Workspace, SessionID: string(run.SessionID)}
	saved, err := engine.SaveDraft(t.Context(), drafts.Change{Key: draftKey, RequestID: "save",
		Text: "queued", Intent: &refs[0]})
	if err != nil {
		t.Fatal(err)
	}
	input.RequestID, input.SessionID, input.Prompt, input.Intent = "queued", run.SessionID, "queued", &refs[1]
	view := queueView(t, engine, key)
	change := core.QueueChange{QueueKey: key, RequestID: "enqueue", Action: "add",
		ExpectedRevision: view.Revision, AfterRunID: view.HeadRunID,
		DraftRevision: saved.Revision, Request: &input}
	if _, err := engine.ChangeQueue(t.Context(), change); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("matching text but another intent consumed the draft: %v", err)
	}
	input.Intent = &refs[0]
	if _, err := engine.ChangeQueue(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	view = queueView(t, engine, key)
	if view.ConsumedDraftRevision != saved.Revision {
		t.Fatal("matching intent did not bind the consumed draft")
	}
	if _, err := engine.SaveDraft(t.Context(), drafts.Change{Key: drafts.Key{Workspace: t.TempDir()},
		RequestID: "foreign", Text: "x", Intent: &refs[0]}); !errors.Is(err, intents.ErrNotFound) {
		t.Fatalf("draft selected an intent from another workspace: %v", err)
	}
}
