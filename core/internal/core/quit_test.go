package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestOwnerQuitStopsTheWorkspaceAndLeavesOtherWorkspacesAlone(t *testing.T) {
	started := make(chan struct{}, 8)
	engine := goalFixtureEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if latestUser(in) == "work" {
			started <- struct{}{}
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "done"}, nil
	}})
	submit := func(input core.Request, id string) core.Run {
		t.Helper()
		input.RequestID, input.Prompt, input.Auth = id, "work", provider.OAuth
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		waitStarted(t, started)
		return run
	}
	follow := func(run core.Run, id string) core.QueueKey {
		t.Helper()
		key := core.QueueKey{Workspace: run.Request.Workspace, SessionID: run.SessionID}
		next := run.Request
		next.RequestID, next.SessionID, next.Prompt = id, run.SessionID, "later"
		mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-" + id, Action: "add", Request: &next})
		return key
	}
	w, w2 := request(t), request(t)
	steered := submit(w, "steered")
	if _, err := engine.Steer(t.Context(), steered.ID, core.Instruction{RequestID: "s1", Text: "first"}); err != nil {
		t.Fatal(err)
	}
	queued := submit(w, "queued")
	queueKey := follow(queued, "F")
	created, err := engine.CreateGoal(t.Context(), goalSpec(t, engine, w))
	if err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *created.Goal, "resume")
	elsewhere := submit(w2, "elsewhere")
	otherKey := follow(elsewhere, "G")

	quit := core.Quit{RequestID: "quit-1", Workspace: w.Workspace}
	receipt, err := engine.Quit(t.Context(), quit)
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[core.RunID]string{}
	for _, session := range receipt.Sessions {
		texts := ""
		for _, input := range session.Inputs {
			texts += input.Source + ":" + input.Text
		}
		if !session.Stopped {
			t.Fatalf("session %s was not stopped: %+v", session.SessionID, receipt)
		}
		inputs[session.RunID] = texts
	}
	if len(receipt.Sessions) != 2 || inputs[steered.ID] != "steer:first" || inputs[queued.ID] != "follow_up:later" {
		t.Fatalf("quit handed back %+v", receipt)
	}
	for _, run := range []core.Run{steered, queued} {
		if final := completed(t, engine, run.ID); final.State != core.Cancelled {
			t.Fatalf("run %s ended %s", run.ID, final.State)
		}
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil || !slices.ContainsFunc(events, func(e core.Event) bool {
			return e.Kind == "instructions_withdrawn" && e.Withdrawal != nil && e.Withdrawal.Stop &&
				strings.HasPrefix(e.Withdrawal.RequestID, "quit-")
		}) {
			t.Fatalf("run %s keeps no mark of the quit: %v", run.ID, err)
		}
	}
	view := queueView(t, engine, queueKey)
	if len(receipt.PausedQueues) != 1 || receipt.PausedQueues[0] != queued.SessionID ||
		!view.Policy.Paused || view.Policy.Reason != core.QuitReason || queueItemState(view, "F") != "withdrawn" {
		t.Fatalf("queue after quit: %+v (receipt %+v)", view, receipt)
	}
	paused, err := engine.Goal(t.Context(), goal.ID)
	if err != nil || len(receipt.PausedGoals) != 1 || receipt.PausedGoals[0] != goal.ID ||
		paused.State != core.GoalPaused || paused.Reason != core.QuitReason {
		t.Fatalf("goal after quit: %+v (receipt %+v): %v", paused, receipt, err)
	}

	if run, _, _, err := engine.Snapshot(elsewhere.ID, 0); err != nil || run.State != core.Running {
		t.Fatalf("a run in another workspace is %s: %v", run.State, err)
	}
	other := queueView(t, engine, otherKey)
	if other.Policy.Paused || queueItemState(other, "G") != "waiting" {
		t.Fatalf("another workspace's queue changed: %+v", other)
	}

	again, err := engine.Quit(t.Context(), quit)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(receipt)
	second, _ := json.Marshal(again)
	if !bytes.Equal(first, second) {
		t.Fatalf("a retry answered\n%s\ninstead of\n%s", second, first)
	}
	if retried := queueView(t, engine, queueKey); retried.Revision != view.Revision {
		t.Fatalf("a retry changed the queue: revision %d, was %d", retried.Revision, view.Revision)
	}
	if retried, err := engine.Goal(t.Context(), goal.ID); err != nil || retried.ControlRevision != paused.ControlRevision {
		t.Fatalf("a retry changed the goal: %+v: %v", retried, err)
	}
}
