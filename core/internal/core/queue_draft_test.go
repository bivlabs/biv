package core_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestFollowUpDraftReceiptDistinguishesConsumedInputFromNewDraft(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	request := request(t)
	run, err := engine.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	key := core.QueueKey{Workspace: request.Workspace, SessionID: run.SessionID}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "pause", Action: "pause"})
	draftKey := drafts.Key{Workspace: key.Workspace, SessionID: string(key.SessionID)}
	saved, err := engine.SaveDraft(t.Context(), drafts.Change{Key: draftKey, RequestID: "draft-B", Text: "B"})
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID, request.SessionID, request.Prompt = "B", run.SessionID, "B"
	receipt := mutateQueue(t, engine, key, core.QueueChange{RequestID: "enqueue-B", Action: "add",
		DraftRevision: saved.Revision, Request: &request})
	waitQueue(t, engine, key, func(v core.QueueView) bool { return v.Hold != "" })
	next, err := engine.SaveDraft(t.Context(), drafts.Change{Key: draftKey, RequestID: "draft-C",
		ExpectedRevision: saved.Revision, Text: "C"})
	if err != nil {
		t.Fatal(err)
	}
	retry, err := engine.ChangeQueue(t.Context(), *receipt.Change)
	if err != nil || retry.Revision != receipt.Revision {
		t.Fatalf("draft edits invalidated an acknowledged queue receipt: %v", err)
	}
	view := queueView(t, engine, key)
	if view.ConsumedDraftRevision != saved.Revision || view.ConsumedDraftRevision == next.Revision {
		t.Fatal("new draft was falsely marked consumed")
	}
	request.RequestID, request.Prompt = "C", "C"
	_, err = engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "stale-draft",
		ExpectedRevision: view.Revision, DraftRevision: saved.Revision, Action: "add", AfterRunID: view.HeadRunID, Request: &request})
	if !errors.Is(err, core.ErrConflict) {
		t.Fatalf("mismatched saved draft was consumed: %v", err)
	}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "enqueue-C", Action: "add",
		DraftRevision: next.Revision, Request: &request})
	if view := queueView(t, engine, key); view.ConsumedDraftRevision != next.Revision {
		t.Fatal("new queue admission did not record its exact draft revision")
	}
}
