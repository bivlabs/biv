package core_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func heldEngine(t *testing.T, release <-chan struct{}) (*core.Engine, <-chan struct{}, *atomic.Int32, func() [][]provider.Message) {
	t.Helper()
	started := make(chan struct{}, 8)
	var calls atomic.Int32
	var mu sync.Mutex
	var later [][]provider.Message
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if latestUser(in) == "work" {
			started <- struct{}{}
			select {
			case <-release:
				return provider.Turn{Text: "done"}, nil
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		mu.Lock()
		later = append(later, in.Messages)
		mu.Unlock()
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine, started, &calls, func() [][]provider.Message {
		mu.Lock()
		defer mu.Unlock()
		return later
	}
}

func waitStarted(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the run never reached the model")
	}
}

func recalledTexts(receipt core.RecallReceipt) []string {
	var texts []string
	for _, input := range receipt.Inputs {
		texts = append(texts, input.Source+":"+input.Text)
	}
	return texts
}

func TestInterruptStopsTheRunAndHandsBackWaitingInputInOrder(t *testing.T) {
	engine, started, _, later := heldEngine(t, nil)
	input := request(t)
	input.Prompt = "work"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	for _, steer := range []core.Instruction{{RequestID: "s1", Text: "first"}, {RequestID: "s2", Text: "second"}} {
		if _, err := engine.Steer(t.Context(), run.ID, steer); err != nil {
			t.Fatal(err)
		}
	}
	key := core.QueueKey{Workspace: input.Workspace, SessionID: run.SessionID}
	follow := input
	follow.RequestID, follow.SessionID, follow.Prompt = "F", run.SessionID, "third"
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-F", Action: "add", Request: &follow})
	recall := core.Recall{RequestID: "esc-1", Workspace: input.Workspace, SessionID: run.SessionID}
	receipt, err := engine.Recall(t.Context(), recall, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"steer:first", "steer:second", "follow_up:third"}
	if got := recalledTexts(receipt); !receipt.Stopped || receipt.RunID != run.ID || strings.Join(got, "|") != strings.Join(want, "|") ||
		receipt.Inputs[2].ItemID != "F" {
		t.Fatalf("interrupt answered %+v", receipt)
	}
	if final := completed(t, engine, run.ID); final.State != core.Cancelled {
		t.Fatalf("the interrupted run ended %s", final.State)
	}
	if state := queueItemState(queueView(t, engine, key), "F"); state != "withdrawn" {
		t.Fatalf("the follow-up is %q", state)
	}
	again, err := engine.Recall(t.Context(), recall, true)
	if err != nil || !again.Stopped || strings.Join(recalledTexts(again), "|") != strings.Join(want, "|") {
		t.Fatalf("a retry answered %+v: %v", again, err)
	}
	if _, err := engine.Recall(t.Context(), recall, false); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("the recall ID was reused for a dequeue: %v", err)
	}
	next := input
	next.RequestID, next.SessionID, next.Prompt = "after", run.SessionID, "again"
	resumed, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, resumed.ID)
	for _, messages := range later() {
		for _, message := range messages {
			if message.Content == "first" || message.Content == "second" {
				t.Fatalf("a taken-back instruction reached the model: %+v", messages)
			}
		}
	}
}

func TestDequeueHandsBackSteersAndTheRunGoesOnWithoutThem(t *testing.T) {
	release := make(chan struct{})
	engine, started, calls, _ := heldEngine(t, release)
	input := request(t)
	input.Prompt = "work"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	if _, err := engine.Steer(t.Context(), run.ID, core.Instruction{RequestID: "keep", Text: "keep me"}); err != nil {
		t.Fatal(err)
	}
	receipt, err := engine.Recall(t.Context(), core.Recall{RequestID: "alt-up", Workspace: input.Workspace, SessionID: run.SessionID}, false)
	if err != nil || receipt.Stopped || strings.Join(recalledTexts(receipt), "|") != "steer:keep me" {
		t.Fatalf("dequeue answered %+v: %v", receipt, err)
	}
	close(release)
	if final := completed(t, engine, run.ID); final.State != core.Completed || calls.Load() != 1 {
		t.Fatalf("run ended %s after %d model calls", final.State, calls.Load())
	}
}

func TestPastInputsComeNewestFirstOnceEach(t *testing.T) {
	release := make(chan struct{})
	engine, started, _, _ := heldEngine(t, release)
	input := request(t)
	submit := func(id, prompt string) core.Run {
		t.Helper()
		next := input
		next.RequestID, next.Prompt = id, prompt
		run, err := engine.Submit(t.Context(), next)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	completed(t, engine, submit("p1", "alpha").ID)
	completed(t, engine, submit("p2", "beta").ID)
	held := submit("p3", "work")
	waitStarted(t, started)
	if _, err := engine.Steer(t.Context(), held.ID, core.Instruction{RequestID: "steer", Text: "gamma"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	completed(t, engine, held.ID)
	completed(t, engine, submit("p4", "alpha").ID)
	all := func(core.Run) bool { return true }
	inputs, err := engine.PastInputs(all, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, past := range inputs {
		got = append(got, past.Kind+":"+past.Text)
	}
	if want := "prompt:alpha|steer:gamma|prompt:work|prompt:beta"; strings.Join(got, "|") != want {
		t.Fatalf("history is %s, want %s", strings.Join(got, "|"), want)
	}
	limited, err := engine.PastInputs(func(run core.Run) bool { return run.Request.Prompt != "work" }, 2)
	if err != nil || len(limited) != 2 || limited[0].Text != "alpha" || limited[1].Text != "beta" {
		t.Fatalf("a filtered, limited history is %+v: %v", limited, err)
	}
}
