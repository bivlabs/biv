package core_test

import (
	"context"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestFollowUpCancelPausesBeforeStoppingTheCurrentRun(t *testing.T) {
	observedPause := make(chan bool, 1)
	started := make(chan struct{})
	var engine *core.Engine
	var key core.QueueKey
	engine = budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if latestUser(in) == "A" {
			close(started)
			<-ctx.Done()
			view, _, _, err := engine.Queue(key, 0)
			observedPause <- err == nil && view.Policy.Paused
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt = "A"
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not start")
	}
	key = core.QueueKey{Workspace: input.Workspace, SessionID: first.SessionID}
	next := input
	next.RequestID, next.SessionID, next.Prompt = "B", first.SessionID, "B"
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-B", Action: "add", Request: &next})
	if err := engine.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	if !queueView(t, engine, key).Policy.Paused {
		t.Fatal("cancel acknowledged before the future queue was durably paused")
	}
	if completed(t, engine, first.ID).State != core.Cancelled || !<-observedPause {
		t.Fatal("the cancelled provider observed an unpaused queue")
	}
	view := waitQueue(t, engine, key, func(view core.QueueView) bool {
		return view.Policy.Paused && queueItemState(view, "B") == "waiting"
	})
	if len(engine.List()) != 1 || view.Items[0].RunID != "" {
		t.Fatal("the cancelled predecessor started queued work")
	}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "resume", Action: "resume"})
	waitQueue(t, engine, key, func(view core.QueueView) bool { return queueItemState(view, "B") == "completed" })
}

func TestFollowUpLateCancelDoesNotRetargetANewerRun(t *testing.T) {
	release := make(chan struct{})
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if latestUser(in) == "B" {
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt = "A"
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	key := core.QueueKey{Workspace: input.Workspace, SessionID: first.SessionID}
	next := input
	next.RequestID, next.SessionID, next.Prompt = "B", first.SessionID, "B"
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-B", Action: "add", Request: &next})
	view := waitQueue(t, engine, key, func(view core.QueueView) bool { return queueItemState(view, "B") == "running" })
	second := view.HeadRunID
	if err := engine.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	view = queueView(t, engine, key)
	if view.Policy.Paused || view.HeadRunID != second || queueItemState(view, "B") != "running" {
		t.Fatal("a late stop targeted a newer head")
	}
	close(release)
	waitQueue(t, engine, key, func(view core.QueueView) bool { return queueItemState(view, "B") == "completed" })
}
