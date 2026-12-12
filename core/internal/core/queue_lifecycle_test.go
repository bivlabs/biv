package core_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func mutateQueue(t *testing.T, engine *core.Engine, key core.QueueKey, change core.QueueChange) core.QueueEvent {
	t.Helper()
	view := queueView(t, engine, key)
	change.QueueKey, change.ExpectedRevision = key, view.Revision
	if change.Action == "add" || change.Action == "resume" {
		change.AfterRunID = view.HeadRunID
	}
	event, err := engine.ChangeQueue(t.Context(), change)
	if err != nil {
		t.Fatalf("%s: %v", change.Action, err)
	}
	return event
}

func TestFollowUpEditsWithdrawsAndReordersOnlyWaitingWork(t *testing.T) {
	seen := make(chan string, 4)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- latestUser(in)
		return provider.Turn{Text: "done"}, nil
	}})
	request := request(t)
	request.Prompt = "A"
	first, err := engine.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	key := core.QueueKey{Workspace: request.Workspace, SessionID: first.SessionID}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "pause", Action: "pause"})
	request.SessionID = first.SessionID
	for _, id := range []string{"B", "C", "D"} {
		next := request
		next.RequestID, next.Prompt = id, id
		mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-" + id, Action: "add", Request: &next})
		waitQueue(t, engine, key, func(v core.QueueView) bool { return strings.HasPrefix(v.Hold, "paused:") })
	}
	edited := request
	edited.RequestID, edited.Prompt = "B-edited", "B revised"
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "edit-B", Action: "edit", ItemID: "B", Request: &edited})
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "move-C", Action: "move", ItemID: "C", BeforeID: "B"})
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "withdraw-D", Action: "withdraw", ItemID: "D"})
	view := queueView(t, engine, key)
	if len(view.Items) != 3 || view.Items[0].ID != "C" || view.Items[1].ID != "B" ||
		view.Items[1].Request.Prompt != "B revised" || queueItemState(view, "D") != "withdrawn" || len(engine.List()) != 1 {
		t.Fatalf("pending edits changed execution or order: %+v", view)
	}
	_, err = engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "stale",
		ExpectedRevision: view.Revision - 1, Action: "withdraw", ItemID: "B"})
	if !errors.Is(err, core.ErrConflict) {
		t.Fatalf("stale queue edit accepted: %v", err)
	}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "resume", Action: "resume"})
	waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, "B") == "completed" })
	want := []string{"A", "C", "B revised"}
	for _, expected := range want {
		select {
		case got := <-seen:
			if got != expected {
				t.Fatalf("execution order = %q, want %q", got, expected)
			}
		default:
			t.Fatal("missing queued execution")
		}
	}
	if len(engine.List()) != 3 {
		t.Fatal("withdrawn work executed")
	}
	view = queueView(t, engine, key)
	_, err = engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "late-edit",
		ExpectedRevision: view.Revision, Action: "edit", ItemID: "B", Request: &edited})
	if !errors.Is(err, core.ErrConflict) {
		t.Fatalf("admitted input was edited: %v", err)
	}
}

func TestFollowUpFailureRequiresExplicitResumeAtCurrentHead(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if latestUser(in) == "A" {
			return provider.Turn{}, errors.New("fixture failure")
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt = "A"
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if completed(t, engine, first.ID).State != core.Failed {
		t.Fatal("fixture did not fail")
	}
	key := core.QueueKey{Workspace: input.Workspace, SessionID: first.SessionID}
	next := input
	next.RequestID, next.SessionID, next.Prompt = "B", first.SessionID, "B"
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-B", Action: "add", Request: &next})
	view := waitQueue(t, engine, key, func(v core.QueueView) bool { return v.Policy.Paused && v.Hold != "" })
	if calls.Load() != 1 || queueItemState(view, "B") != "waiting" {
		t.Fatal("failed predecessor advanced automatically")
	}
	_, err = engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "wrong-head",
		ExpectedRevision: view.Revision, Action: "resume", AfterRunID: "another-run"})
	if !errors.Is(err, core.ErrConflict) {
		t.Fatalf("resume ignored its predecessor identity: %v", err)
	}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "resume", Action: "resume"})
	waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, "B") == "completed" })
	if calls.Load() != 2 {
		t.Fatalf("resume repeated or omitted work: %d", calls.Load())
	}
}
