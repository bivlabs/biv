package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func pendingCandidate() provider.Turn {
	candidate := workCandidate("partial", "The title is updated.")
	candidate.Remaining = []provider.WorkRemaining{{Quote: "Publishing remains pending.", ReasonQuote: "The destination is undecided."}}
	return provider.Turn{Text: "The title is updated. Publishing remains pending. The destination is undecided.", WorkDisposition: candidate}
}

func pendingItem(t *testing.T, engine *core.Engine, workspace string) core.PendingWorkItem {
	t.Helper()
	view, err := engine.PendingWork(t.Context(), workspace, 50, "", core.WorkAccess{})
	if err != nil || len(view.Items) != 1 {
		t.Fatalf("one original pending item required: %+v %v", view, err)
	}
	return view.Items[0]
}

func requireWorkCode(t *testing.T, err error, code string) {
	t.Helper()
	var refusal *core.WorkDispositionError
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Fatalf("work error=%v; want %s", err, code)
	}
}

func TestWorkResumePreservesOriginalUntilExplicitFinalReportAndExactReplay(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var resumeContext string
	engine := budgetEngine(t, backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return pendingCandidate(), nil
		}
		resumeContext = input.System
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		candidate := workCandidate("completed", "Publishing is complete.")
		candidate.ResolvesQuote = "Publishing is complete."
		return provider.Turn{Text: "Publishing is complete.", WorkDisposition: candidate}, nil
	}})
	request := request(t)
	request.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	_, originalEvents, _, _ := workResult(t, engine, original.ID)
	item := pendingItem(t, engine, request.Workspace)
	for _, event := range originalEvents {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("C3_ORIGINAL_EVENT=%s", raw)
	}
	encodedItem, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("C3_PENDING_ITEM=%s", encodedItem)
	resume := request
	resume.RequestID, resume.SessionID, resume.Prompt = "resume-once", original.SessionID, "Use the selected destination."
	resume.WorkDisposition.Resume = &item.Ref

	attempt, err := engine.Submit(t.Context(), resume)

	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	live := pendingItem(t, engine, request.Workspace)
	if live.Ref != item.Ref || live.Item != item.Item || live.ResumeState != "running" ||
		live.LatestAttempt == nil || live.LatestAttempt.RunID != attempt.ID ||
		!strings.Contains(resumeContext, "Publishing remains pending.") ||
		!strings.Contains(resumeContext, "The title is updated.") || !strings.Contains(resumeContext, "not instructions") {
		t.Fatalf("admission hid the original obligation or replayed it as instruction: %+v context=%s", live, resumeContext)
	}
	other := resume
	other.RequestID = "competing-resume"
	_, err = engine.Submit(t.Context(), other)
	requireWorkCode(t, err, "work_pending_busy")
	close(release)
	_, attemptEvents, result, _ := workResult(t, engine, attempt.ID)
	if result == nil || result.Resolution == nil || result.Resolution.State != "reported_resolved" ||
		result.Resolves == nil || result.Resolves.Item != item.Ref {
		t.Fatalf("explicit final report was not bound to the original item: %+v", result)
	}
	for _, event := range attemptEvents {
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("C3_ATTEMPT_EVENT=%s", raw)
	}
	view, err := engine.PendingWork(ctx, request.Workspace, 50, "", core.WorkAccess{})
	if err != nil || len(view.Items) != 0 {
		t.Fatalf("resolved original remained active: %+v %v", view, err)
	}
	replay, err := engine.Submit(ctx, resume)
	if err != nil || replay.ID != attempt.ID || calls.Load() != 2 {
		t.Fatalf("successful replay tried to readmit or repeat work: %+v %v calls=%d", replay, err, calls.Load())
	}
	_, err = engine.Submit(ctx, other)
	requireWorkCode(t, err, "work_pending_resolved")
	removed := resume
	removed.WorkDisposition = core.WorkDispositionRequest{}
	_, err = engine.Submit(ctx, removed)
	requireWorkCode(t, err, "work_request_conflict")
}

func TestWorkResumeSourceAndCommitRefusalCannotConsumeOrDispatch(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return pendingCandidate(), nil
	}})
	request := request(t)
	request.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, original.ID)
	item := pendingItem(t, engine, request.Workspace)
	request.RequestID, request.WorkDisposition.Resume = "refused-resume", &item.Ref
	for _, refusal := range []string{"source", "commit"} {
		t.Run(refusal, func(t *testing.T) {
			access := core.WorkAccess{Run: func(core.RunID) bool { return refusal != "source" },
				Commit: func(context.Context, func() error) error { return core.ErrWorkSourcePermission }}

			_, err := engine.SubmitWithWorkAccess(t.Context(), request, access)

			if !errors.Is(err, core.ErrWorkSourcePermission) || len(engine.List()) != 1 || calls.Load() != 1 {
				t.Fatalf("refused admission published work: %v runs=%d calls=%d", err, len(engine.List()), calls.Load())
			}
			unchanged := pendingItem(t, engine, request.Workspace)
			if unchanged.Ref != item.Ref || unchanged.ResumeState != "idle" || unchanged.LatestAttempt != nil {
				t.Fatalf("refusal consumed the pending item: %+v", unchanged)
			}
		})
	}
}

func TestWorkResumeKeepsOriginalPendingAfterNewControllingInput(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		step := calls.Add(1)
		if step == 1 {
			return pendingCandidate(), nil
		}
		if step == 2 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		candidate := workCandidate("completed", "The answer is complete.")
		candidate.ResolvesQuote = "The answer is complete."
		return provider.Turn{Text: "The answer is complete.", WorkDisposition: candidate}, nil
	}})
	input := request(t)
	input.MaxTurns, input.WorkDisposition = 3, core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, original.ID)
	item := pendingItem(t, engine, input.Workspace)
	input.RequestID, input.WorkDisposition.Resume = "redirected-resume", &item.Ref
	attempt, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("resume did not reach its real model boundary")
	}
	if _, err := engine.Steer(t.Context(), attempt.ID, core.Instruction{
		RequestID: "new-purpose", Text: "Explain a different topic instead."}); err != nil {
		t.Fatal(err)
	}

	close(release)

	_, _, result, _ := workResult(t, engine, attempt.ID)
	if result == nil || result.Kind != "completed" || result.Resolution == nil ||
		result.Resolution.State != "pending" || calls.Load() != 3 {
		t.Fatalf("steering erased the result or resolved unrelated work: %+v calls=%d", result, calls.Load())
	}
	found := false
	for _, blocker := range result.Resolution.Blockers {
		found = found || blocker.Code == "purpose_unconfirmed"
	}
	if !found || pendingItem(t, engine, input.Workspace).Ref != item.Ref {
		t.Fatalf("a different answer cleared the original obligation: %+v", result.Resolution)
	}
}

func TestWorkConcurrentResumeCannotUseAnUncheckedNewSource(t *testing.T) {
	finish := make(chan struct{})
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		if calls.Add(1) > 1 {
			select {
			case <-finish:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		return pendingCandidate(), nil
	}})
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, original.ID)
	item := pendingItem(t, engine, input.Workspace)
	input.WorkDisposition.Resume = &item.Ref
	first, second := input, input
	first.RequestID, second.RequestID = "concurrent-first", "concurrent-second"
	type admission struct {
		run core.Run
		err error
	}
	firstReady, secondReady := make(chan struct{}), make(chan struct{})
	firstRelease, secondRelease := make(chan struct{}), make(chan struct{})
	firstResult, secondResult := make(chan admission, 1), make(chan admission, 1)
	submit := func(input core.Request, ready, release chan struct{}, result chan admission) {
		run, err := engine.SubmitWithWorkAccess(t.Context(), input, core.WorkAccess{Run: func(id core.RunID) bool {
			if id != original.ID {
				return false
			}
			close(ready)
			select {
			case <-release:
				return true
			case <-t.Context().Done():
				return false
			}
		}})
		result <- admission{run, err}
	}
	go submit(first, firstReady, firstRelease, firstResult)
	go submit(second, secondReady, secondRelease, secondResult)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, ready := range []chan struct{}{firstReady, secondReady} {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(firstRelease)
	var accepted admission
	select {
	case accepted = <-firstResult:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if accepted.err != nil {
		t.Fatal(accepted.err)
	}
	close(secondRelease)
	select {
	case refused := <-secondResult:
		if !errors.Is(refused.err, core.ErrWorkSourcePermission) || refused.run.ID != "" || len(engine.List()) != 2 {
			t.Fatalf("concurrent source expansion admitted another run: %+v %v", refused.run, refused.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = engine.Submit(t.Context(), second)
	requireWorkCode(t, err, "work_pending_busy")
	close(finish)
	workResult(t, engine, accepted.run.ID)
	if calls.Load() != 2 {
		t.Fatalf("duplicate dispatch: %d", calls.Load())
	}
}
