package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func queueView(t *testing.T, engine *core.Engine, key core.QueueKey) core.QueueView {
	t.Helper()
	view, _, _, err := engine.Queue(key, 0)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func waitQueue(t *testing.T, engine *core.Engine, key core.QueueKey, ready func(core.QueueView) bool) core.QueueView {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		view, _, changed, err := engine.Queue(key, 0)
		if err != nil {
			t.Fatal(err)
		}
		if ready(view) {
			return view
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("queue did not settle: %+v", view)
		}
	}
}

func queueItemState(view core.QueueView, id string) string {
	for _, item := range view.Items {
		if item.ID == id {
			return item.State
		}
	}
	return ""
}

func latestUser(input provider.Input) string {
	for i := len(input.Messages) - 1; i >= 0; i-- {
		if input.Messages[i].Role == provider.User {
			return input.Messages[i].Content
		}
	}
	return ""
}

func TestFollowUpAdmissionWaitsAndRunsItsFrozenInputExactlyOnce(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	seen := make(chan provider.Input, 5)
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		seen <- in
		if latestUser(in) == "A" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		if latestUser(in) == "B" {
			for _, message := range in.Messages {
				if message.Role == provider.ToolRole && message.ToolCallID == "queued-inspect" {
					return provider.Turn{Text: "done"}, nil
				}
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "queued-inspect", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/usr/bin/printf","queued-investigation-result"]}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	first := request(t)
	first.Prompt, first.Mode, first.AllowExec, first.Investigation = "A", "plan", true, true
	first, err := core.ParseRequest(first)
	if err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	readyCtx, readyCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer readyCancel()
	select {
	case <-started:
	case <-readyCtx.Done():
		t.Fatal(readyCtx.Err())
	}
	key := core.QueueKey{Workspace: first.Workspace, SessionID: run.SessionID}
	data := imageBytes(t)
	ref, err := engine.Images.Put(t.Context(), "queued.png", data)
	if err != nil {
		t.Fatal(err)
	}
	next := first
	next.RequestID, next.SessionID, next.Prompt = "queued-B", run.SessionID, "B"
	next.Images, next.Reasoning = []images.Ref{ref}, provider.Reasoning{Effort: "high"}
	input := core.QueueChange{QueueKey: key, RequestID: "enqueue-B", Action: "add", AfterRunID: run.ID, Request: &next}
	receipt, err := engine.ChangeQueue(t.Context(), input)
	if err != nil || receipt.Revision != 1 {
		t.Fatalf("queue admission: %+v %v", receipt, err)
	}
	original := input
	originalRequest := next
	originalRequest.Images = []images.Ref{ref}
	original.Request = &originalRequest
	next.Prompt, next.Images[0].Name, next.Reasoning.Effort = "later edit", "changed.png", "low"
	next.AllowExec, next.Investigation = false, false
	view := waitQueue(t, engine, key, func(v core.QueueView) bool { return v.Hold != "" })
	if len(view.Items) != 1 || view.Items[0].State != "waiting" || view.Items[0].RunID != "" ||
		view.Items[0].Request.Prompt != "B" || view.Items[0].Request.Images[0] != ref ||
		!view.Items[0].Request.AllowExec || !view.Items[0].Request.Investigation || calls.Load() != 1 {
		t.Fatalf("waiting input was changed or executed early: %+v", view)
	}
	_, queueEvents, _, err := engine.Queue(key, 0)
	if err != nil {
		t.Fatal(err)
	}
	recorded := false
	for _, event := range queueEvents {
		if event.Change == nil || event.Change.RequestID != "enqueue-B" {
			continue
		}
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var restored core.QueueEvent
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(err)
		}
		if restored.Change == nil || restored.Change.Request == nil {
			t.Fatal("queue record lost its original request")
		}
		frozen := restored.Change.Request
		if frozen.Mode != "plan" || !frozen.AllowExec || !frozen.Investigation ||
			frozen.Prompt != "B" || !reflect.DeepEqual(frozen.Images, originalRequest.Images) ||
			frozen.Reasoning.Effort != "high" {
			t.Fatalf("queue record lost frozen investigation authority or input: %+v", frozen)
		}
		recorded = true
	}
	if !recorded {
		t.Fatal("queue admission has no durable original request")
	}
	_, sourceEvents, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range sourceEvents {
		if event.Kind == "instruction_queued" {
			t.Fatal("follow-up work was submitted as steer")
		}
	}
	close(release)
	waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, "queued-B") == "completed" })
	var received provider.Input
	for range 3 {
		select {
		case in := <-seen:
			if latestUser(in) == "B" {
				received = in
			}
		default:
			t.Fatal("completed queue input did not reach the backend")
		}
	}
	if received.Reasoning.Effort != "high" || !bytes.Equal(received.ImageData[ref.ID], data) {
		t.Fatal("queue changed reasoning or original image bytes")
	}
	commandObserved := false
	for _, message := range received.Messages {
		if message.Role == provider.ToolRole && message.ToolCallID == "queued-inspect" {
			commandObserved = !message.IsError && strings.Contains(message.Content, "queued-investigation-result")
		}
	}
	if !commandObserved {
		t.Fatal("queued investigation did not execute its frozen command grant")
	}
	retry, err := engine.ChangeQueue(t.Context(), original)
	if err != nil || retry.Revision != receipt.Revision || calls.Load() != 3 {
		t.Fatalf("queue retry executed twice or lost its original receipt: %+v %v", retry, err)
	}
	changed := original
	changedRequest := originalRequest
	changedRequest.Prompt = "different"
	changed.Request = &changedRequest
	if _, err := engine.ChangeQueue(t.Context(), changed); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("queue mutation ID accepted different content: %v", err)
	}
	view = queueView(t, engine, key)
	third := originalRequest
	third.RequestID, third.Prompt = "queued-C", "C"
	_, err = engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "enqueue-C",
		ExpectedRevision: view.Revision, Action: "add", AfterRunID: view.HeadRunID, Request: &third})
	if err != nil {
		t.Fatal(err)
	}
	waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, "queued-C") == "completed" })
	if calls.Load() != 4 {
		t.Fatalf("idle transition lost or duplicated work: %d calls", calls.Load())
	}
}

func TestFollowUpWaitsForRequiredQuestionWithoutTurningAnswerIntoSteer(t *testing.T) {
	var aCalls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if latestUser(in) == "A" && aCalls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{questionCall(t, true, false)}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt = "A"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	question := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.Kind == "question_requested" })
	key := core.QueueKey{Workspace: input.Workspace, SessionID: run.SessionID}
	next := input
	next.RequestID, next.SessionID, next.Prompt = "after-question", run.SessionID, "B"
	_, err = engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "enqueue",
		Action: "add", AfterRunID: run.ID, Request: &next})
	if err != nil {
		t.Fatal(err)
	}
	view := waitQueue(t, engine, key, func(v core.QueueView) bool { return strings.Contains(v.Hold, "required question") })
	if view.Policy.Paused || queueItemState(view, next.RequestID) != "waiting" || len(engine.List()) != 1 {
		t.Fatal("required decision was skipped or turned into a new run")
	}
	answer := answerFor(question)
	answer.Text = "HTML, please."
	if _, err := engine.AnswerQuestion(t.Context(), run.ID, answer); err != nil {
		t.Fatal(err)
	}
	view = waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, next.RequestID) == "completed" })
	if !reflect.DeepEqual(view.Items[0].Request, next) {
		t.Fatal("question handling changed the queued request")
	}
}
