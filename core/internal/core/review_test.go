package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReviewBindsActualCommandAndAcceptanceToObservedCode(t *testing.T) {
	input := request(t)
	input.AllowWrite, input.AllowExec = true, true
	input.Evidence = &evidence.Scope{Paths: []string{"task.txt"}, Exclude: []string{}}
	path := filepath.Join(input.Workspace, "task.txt")
	if err := os.WriteFile(path, []byte("user baseline"), 0600); err != nil {
		t.Fatal(err)
	}
	turns := 0
	adapter := backend{func(_ context.Context, _ provider.Input) (provider.Turn, error) {
		turns++
		if turns == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "edit", Name: "edit_file", Arguments: json.RawMessage(`{"path":"task.txt","old":"user baseline","new":"reviewed"}`)},
				{ID: "check", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","test \"$(cat task.txt)\" = reviewed && printf checked"],"timeout_seconds":5}`)},
			}}, nil
		}
		return provider.Turn{Text: "finished"}, nil
	}}
	directory := t.TempDir()
	config := core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Completed {
		t.Fatalf("run failed: %+v", final)
	}
	duplicate, err := engine.Submit(t.Context(), input)
	if err != nil || duplicate.ID != run.ID {
		t.Fatalf("equivalent evidence scope broke request idempotence: %+v %v", duplicate, err)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var baseline *evidence.Observation
	var check core.CheckRef
	for _, event := range events {
		switch event.Kind {
		case "workspace_baseline":
			baseline = event.Workspace
		case "command_finished":
			check = core.CheckRef{RunID: run.ID, Sequence: event.Sequence}
			receipt := event.Command.Receipt
			if receipt.Outcome != "exited" || receipt.ExitCode == nil || *receipt.ExitCode != 0 ||
				string(receipt.Output) != "checked" || receipt.OutputState != "complete" {
				t.Fatalf("actual command facts lost: %+v", receipt)
			}
		}
	}
	if baseline == nil || !baseline.Complete || len(baseline.Entries) != 1 ||
		string(baseline.Entries[0].Content) != "user baseline" || check.Sequence == 0 {
		t.Fatal("baseline or actual command event missing")
	}
	review, err := engine.Review(t.Context(), run.ID, core.ReviewRequest{RequestID: "review", Checks: []core.CheckRef{check}})
	if err != nil {
		t.Fatal(err)
	}
	if review.Review.Target.SHA256 == baseline.SHA256 ||
		len(review.Review.Checks) != 1 || review.Review.Checks[0].Binding != "same_observed_state" {
		t.Fatalf("check is not bound to edited target: %+v", review.Review)
	}
	again, err := engine.Review(t.Context(), run.ID, core.ReviewRequest{RequestID: "review", Checks: []core.CheckRef{check}})
	if err != nil || again.Sequence != review.Sequence {
		t.Fatalf("review was not idempotent: %v", err)
	}
	if _, err := engine.Review(t.Context(), run.ID, core.ReviewRequest{RequestID: "review"}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("review ID reuse accepted different checks: %v", err)
	}
	accepted, err := engine.Accept(t.Context(), run.ID, core.AcceptanceRequest{RequestID: "accept", ReviewSequence: review.Sequence})
	if err != nil || accepted.Acceptance == nil || accepted.Acceptance.TargetSHA256 != review.Review.Target.SHA256 ||
		accepted.Acceptance.Source != "local_api" || accepted.Acceptance.HumanIdentity != "unverified" {
		t.Fatalf("acceptance missing explicit provenance: %+v %v", accepted, err)
	}
	after, _, _, _ := engine.Snapshot(run.ID, 0)
	if after.State != final.State || !after.UpdatedAt.Equal(final.UpdatedAt) || after.Sequence != accepted.Sequence {
		t.Fatal("post-run review changed execution outcome or elapsed time")
	}
	if err := os.WriteFile(path, []byte("later edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Accept(t.Context(), run.ID, core.AcceptanceRequest{RequestID: "accept-stale", ReviewSequence: review.Sequence}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("stale review accepted: %v", err)
	}
	stale, err := engine.Review(t.Context(), run.ID, core.ReviewRequest{RequestID: "review-later", Checks: []core.CheckRef{check}})
	if err != nil || stale.Review.Checks[0].Binding != "stale" {
		t.Fatalf("old successful command called current: %+v %v", stale, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	reopened, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	engine = reopened
	duplicate, err = engine.Submit(t.Context(), input)
	if err != nil || duplicate.ID != run.ID {
		t.Fatalf("reopened evidence request lost idempotence: %+v %v", duplicate, err)
	}
	replayed, err := engine.Accept(t.Context(), run.ID, core.AcceptanceRequest{RequestID: "accept", ReviewSequence: review.Sequence})
	if err != nil || replayed.Sequence != accepted.Sequence {
		t.Fatalf("historical acceptance receipt did not survive restart: %+v %v", replayed, err)
	}
}

func TestIncompleteBaselinePreventsModelAndToolEffects(t *testing.T) {
	input := request(t)
	input.Evidence = &evidence.Scope{Paths: []string{"large"}}
	if err := os.WriteFile(filepath.Join(input.Workspace, "large"), make([]byte, (1<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	called := make(chan struct{}, 1)
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			called <- struct{}{}
			return provider.Turn{Text: "should not execute"}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed {
		t.Fatalf("incomplete baseline did not fail closed: %+v", final)
	}
	select {
	case <-called:
		t.Fatal("model ran before a complete baseline")
	default:
	}
	if _, err := engine.Review(t.Context(), run.ID, core.ReviewRequest{RequestID: "no-baseline"}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("retroactive baseline was created: %v", err)
	}
}

func TestReviewDistinguishesChangedCommandAndBlocksActiveWriters(t *testing.T) {
	input := request(t)
	input.AllowExec = true
	input.Evidence = &evidence.Scope{Paths: []string{"task.txt"}}
	path := filepath.Join(input.Workspace, "task.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	writerStarted := make(chan struct{})
	turns := 0
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		for _, message := range in.Messages {
			if message.Role == provider.User && message.Content == "hold writer" {
				close(writerStarted)
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}
		}
		turns++
		if turns == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "mutating-check", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","printf after > task.txt; exit 2"],"timeout_seconds":5}`)}}}, nil
		}
		return provider.Turn{Text: "finished"}, nil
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
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("tool failure should remain a recorded fact: %+v", final)
	}
	_, events, _, _ := engine.Snapshot(run.ID, 0)
	var check core.CheckRef
	for _, event := range events {
		if event.Kind == "command_finished" {
			check = core.CheckRef{RunID: run.ID, Sequence: event.Sequence}
		}
	}
	review, err := engine.Review(t.Context(), run.ID, core.ReviewRequest{RequestID: "changed", Checks: []core.CheckRef{check}})
	if err != nil {
		t.Fatal(err)
	}
	if got := review.Review.Checks[0]; got.Binding != "changed_during_command" ||
		got.Receipt.ExitCode == nil || *got.Receipt.ExitCode != 2 {
		t.Fatalf("failed mutating check became a current success: %+v", got)
	}
	writer := input
	writer.RequestID, writer.Prompt, writer.Evidence = "writer", "hold writer", nil
	active, err := engine.Submit(t.Context(), writer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-writerStarted:
	case <-ctx.Done():
		t.Fatal("writer did not start")
	}
	if _, err := engine.Review(ctx, run.ID, core.ReviewRequest{RequestID: "busy"}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("review raced an active workspace writer: %v", err)
	}
	if _, err := engine.Accept(ctx, run.ID, core.AcceptanceRequest{RequestID: "busy-accept", ReviewSequence: review.Sequence}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("acceptance raced an active workspace writer: %v", err)
	}
	if err := engine.Cancel(active.ID); err != nil {
		t.Fatal(err)
	}
	completed(t, engine, active.ID)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	incomplete, err := engine.Review(ctx, run.ID, core.ReviewRequest{RequestID: "incomplete", Checks: []core.CheckRef{check}})
	if err != nil || incomplete.Review.Target.Complete || !incomplete.Review.Diff.Incomplete ||
		incomplete.Review.Checks[0].Binding != "unknown" {
		t.Fatalf("incomplete target has fabricated certainty: %+v %v", incomplete, err)
	}
	if _, err := engine.Accept(ctx, run.ID, core.AcceptanceRequest{RequestID: "incomplete-accept", ReviewSequence: incomplete.Sequence}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("incomplete target accepted: %v", err)
	}
}
