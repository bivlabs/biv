package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkFinalCandidateIsDiscardedWhenSteeringChangesTheAnswer(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{Text: "The earlier task is complete.",
				WorkDisposition: workCandidate("completed", "The earlier task is complete.")}, nil
		}
		if in.Messages[len(in.Messages)-1].Content != "Explain the new question instead." {
			return provider.Turn{}, fmt.Errorf("accepted steering was not applied")
		}
		return provider.Turn{Text: "Here is the new answer."}, nil
	}})
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	run, err := engine.Submit(t.Context(), input)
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
	if _, err := engine.Steer(ctx, run.ID, core.Instruction{
		RequestID: "redirect", Text: "Explain the new question instead."}); err != nil {
		t.Fatal(err)
	}

	close(release)

	_, events, result, _ := workResult(t, engine, run.ID)
	if result != nil || calls.Load() != 2 {
		t.Fatalf("earlier candidate survived a new input: %+v calls=%d", result, calls.Load())
	}
	last := ""
	for _, event := range events {
		if event.Message != nil && event.Message.Role == provider.Assistant {
			last = event.Message.Content
		}
	}
	if last != "Here is the new answer." {
		t.Fatalf("steered public answer lost: %q", last)
	}
}

func TestWorkFinalCandidateIsDiscardedWhenARealChildAddsItsResult(t *testing.T) {
	childStarted, parentCandidate, finishChild := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var roots, calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if in.Messages[0].Content == "work-child" {
			if in.WorkDisposition {
				t.Error("child inherited ordinary-work negotiation")
			}
			close(childStarted)
			select {
			case <-finishChild:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{Text: "The child result is available."}, nil
		}
		switch roots.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "child", Name: "task_spawn",
				Arguments: json.RawMessage(`{"request_id":"child","prompt":"work-child","mode":"plan","allow_write":false,"allow_exec":false,"max_turns":1,"timeout_seconds":10}`)}}}, nil
		case 2:
			close(parentCandidate)
			return provider.Turn{Text: "Premature completion.",
				WorkDisposition: workCandidate("completed", "Premature completion.")}, nil
		default:
			found := false
			for _, message := range in.Messages {
				found = found || strings.Contains(message.Content, "The child result is available.")
			}
			if !found {
				return provider.Turn{}, fmt.Errorf("child output was not adopted")
			}
			return provider.Turn{Text: "The actual final answer."}, nil
		}
	}})
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	input.MaxTasks, input.TaskTurns, input.MaxTurns, input.Timeout = 1, 1, 4, 15
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, signal := range []<-chan struct{}{childStarted, parentCandidate} {
		select {
		case <-signal:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	close(finishChild)

	_, _, result, _ := workResult(t, engine, run.ID)
	if result != nil || calls.Load() != 4 {
		t.Fatalf("pre-adoption candidate was revived: %+v calls=%d", result, calls.Load())
	}
}

func TestImportedAndForkedWorkDoesNotRecreatePendingObligations(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return pendingCandidate(), nil
		}
		if in.WorkDisposition {
			return provider.Turn{}, fmt.Errorf("fork inherited C3 negotiation")
		}
		return provider.Turn{Text: "A new ordinary answer."}, nil
	}})
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	original, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	_, events, _, _ := workResult(t, engine, original.ID)
	var export strings.Builder
	for _, event := range events {
		if err := json.NewEncoder(&export).Encode(event); err != nil {
			t.Fatal(err)
		}
	}

	imported, err := engine.ImportSession(t.Context(), core.SessionImportRequest{
		RequestID: "import", Workspace: input.Workspace, File: "conversation.jsonl", Data: []byte(export.String())})

	if err != nil || imported.Request.WorkDisposition.Version != 0 || calls.Load() != 1 {
		t.Fatalf("import recreated metadata or executed work: %+v %v", imported, err)
	}
	fork := input
	fork.RequestID, fork.WorkDisposition = "fork", core.WorkDispositionRequest{}
	fork.Fork = &core.ForkReference{RunID: imported.ID, Sequence: imported.Sequence}
	branch, err := engine.Submit(t.Context(), fork)
	if err != nil {
		t.Fatal(err)
	}
	workResult(t, engine, branch.ID)
	if item := pendingItem(t, engine, input.Workspace); item.Ref.RunID != original.ID {
		t.Fatalf("fork/import copied a pending identity: %+v", item)
	}
	if filepath.IsAbs(imported.Request.Import.File) {
		t.Fatal("import exposed a caller filesystem path")
	}
}
