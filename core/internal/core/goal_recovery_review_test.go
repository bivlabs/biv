package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type goalRecoveryFixture struct {
	engine *core.Engine
	config core.Config
	goal   core.Goal
	calls  atomic.Int32
	path   string
}

func newGoalRecoveryFixture(t *testing.T) *goalRecoveryFixture {
	t.Helper()
	return newGoalRecoveryFixtureCase(t, nil, nil, nil)
}

func newGoalRecoveryFixtureWithProgress(t *testing.T, progress *provider.Progress) *goalRecoveryFixture {
	t.Helper()
	return newGoalRecoveryFixtureCase(t, progress, nil, nil)
}

func newGoalRecoveryFixtureCase(t *testing.T, progress *provider.Progress, prepare func(*core.Request), first []provider.ToolCall, configure ...func(*core.Config)) *goalRecoveryFixture {
	t.Helper()
	f := &goalRecoveryFixture{}
	written := make(chan struct{})
	var roots atomic.Int32
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		f.calls.Add(1)
		if input.Messages[0].Content == "recovery-child" {
			return provider.Turn{Text: "Read-only child finished"}, nil
		}
		switch roots.Add(1) {
		case 1:
			if first != nil {
				return provider.Turn{ToolCalls: first}, nil
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
				Arguments: json.RawMessage(`{"path":"recovery-private.txt","content":"applied\n"}`)}}}, nil
		case 2:
			if progress != nil {
				if err := provider.ReportProgress(ctx, *progress); err != nil {
					return provider.Turn{}, err
				}
			}
			close(written)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		default:
			return provider.Turn{Text: "Unexpected reexecution"}, nil
		}
	}}
	f.config = core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
		Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	for _, apply := range configure {
		apply(&f.config)
	}
	var err error
	f.engine, err = newTestEngine(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if f.engine != nil {
			if err := f.engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	input := request(t)
	input.Prompt, input.AllowWrite, input.AllowExec, input.MaxTurns, input.Timeout = "hold-after-submit", true, false, 3, 300
	f.path = filepath.Join(input.Workspace, "recovery-private.txt")
	if err := os.WriteFile(f.path, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if prepare != nil {
		prepare(&input)
	}
	spec := goalSpec(t, f.engine, input)
	spec.Limits.Deadline = time.Now().UTC().Add(10 * time.Minute)
	admitted, err := f.engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	f.goal = *admitted.Goal
	if err := f.engine.StartGoals(filepath.Join(f.config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, f.engine, f.goal, "resume")
	select {
	case <-written:
	case <-time.After(15 * time.Second):
		t.Fatal("the real file writer did not finish")
	}
	pending := waitGoal(t, f.engine, f.goal.ID, func(goal core.Goal) bool {
		return goal.Operation != nil && goal.Operation.RunID != ""
	})
	wantCalls := int32(2)
	for _, child := range f.engine.List() {
		if child.ParentRunID == pending.Operation.RunID {
			wantCalls++
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			result, err := f.engine.TaskStatus(ctx, pending.Operation.RunID, child.ID, true)
			cancel()
			if err != nil || result.Run.State != core.Completed {
				t.Fatalf("child did not finish: %+v %v", result, err)
			}
		}
	}
	run, events, _, err := f.engine.Snapshot(pending.Operation.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var prefix bytes.Buffer
	applied, unobserved := 0, 0
	var toolErrors []string
	for _, event := range events {
		if event.Message != nil && event.Message.Role == provider.ToolRole && event.Message.IsError {
			toolErrors = append(toolErrors, event.Message.Content)
		}
		if event.Kind == "file_write_unobserved" && event.File != nil && event.File.StartedSequence != 0 {
			unobserved++
		}
		if event.File != nil && event.File.Outcome == "applied" {
			applied++
		}
		if err := json.NewEncoder(&prefix).Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	if applied+unobserved != 1 || len(toolErrors) != 0 {
		t.Fatalf("fixture has no unique actual file outcome: applied=%d unobserved=%d; tool errors: %v", applied, unobserved, toolErrors)
	}
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	f.engine = nil
	if err := os.WriteFile(filepath.Join(f.config.Directory, "runs", string(run.ID)+".jsonl"), prefix.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	f.reopen(t, true)
	f.goal = waitGoal(t, f.engine, f.goal.ID, holdSettled)
	if f.goal.UncertainRun != run.ID || f.calls.Load() != wantCalls {
		t.Fatalf("crash recovery replayed work or lost its exact run: %+v calls=%d", f.goal, f.calls.Load())
	}
	return f
}

func (f *goalRecoveryFixture) reopen(t *testing.T, start bool) {
	t.Helper()
	if f.engine != nil {
		if err := f.engine.Close(); err != nil {
			t.Fatal(err)
		}
		f.engine = nil
	}
	var err error
	f.engine, err = newTestEngine(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	if start {
		if err := f.engine.StartGoals(filepath.Join(f.config.Directory, "core.sock")); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *goalRecoveryFixture) review(t *testing.T, id string) core.GoalRecoveryReview {
	t.Helper()
	review, err := f.engine.ReviewGoal(t.Context(), f.goal.ID, core.GoalRecoveryRequest{
		RequestID: id, ExpectedControl: f.goal.ControlRevision, UncertainRun: f.goal.UncertainRun}, core.GoalRecoveryAccess{})
	if err != nil {
		t.Fatal(err)
	}
	return review
}

func (f *goalRecoveryFixture) resume(id, review string) core.GoalChange {
	return core.GoalChange{RequestID: id, ExpectedControl: f.goal.ControlRevision, Action: "resume",
		ReconciledRun: f.goal.UncertainRun, Reason: "Inspected the interrupted local effect", RecoveryReviewID: core.GoalRecoveryID(review)}
}

func TestGoalRecoveryReviewConsumesOnlyOriginalInterruptedResult(t *testing.T) {
	f := newGoalRecoveryFixture(t)
	review := f.review(t, "inspection")
	if !slices.Equal(review.AllowedActions, []string{"defer", "resume"}) || len(review.Confirmed) != 1 ||
		review.Confirmed[0].Kind != "file_applied_and_matches" || len(review.Unconfirmed) != 0 {
		t.Fatalf("closed local effect was not explained: %+v", review)
	}
	observed, err := f.engine.Goal(t.Context(), f.goal.ID)
	if err != nil || observed.Sequence != f.goal.Sequence+1 || observed.ControlRevision != f.goal.ControlRevision ||
		observed.State != core.GoalHeld || observed.Usage != f.goal.Usage || f.calls.Load() != 2 {
		t.Fatalf("inspection executed or controlled work: %+v calls=%d error=%v", observed, f.calls.Load(), err)
	}
	replay := f.review(t, "inspection")
	if !reflect.DeepEqual(review, replay) {
		t.Fatalf("review replay changed the observation: %+v %+v", review, replay)
	}

	change := f.resume("consume", review.ReviewID)
	receipt, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, change)

	if err != nil || receipt.Goal.Operation != nil || receipt.Goal.UncertainRun != "" ||
		receipt.Goal.ReconciledRun != f.goal.UncertainRun || receipt.Goal.ControlRevision != f.goal.ControlRevision+1 ||
		receipt.Goal.Usage != f.goal.Usage || !reflect.DeepEqual(receipt.Goal.LastResult, f.goal.LastResult) {
		t.Fatalf("control lost or replayed the interrupted result: %+v %v", receipt, err)
	}
	settled := waitGoal(t, f.engine, f.goal.ID, holdSettled)
	if settled.Operation != nil || f.calls.Load() != 2 {
		t.Fatalf("continuation replayed the old model: %+v calls=%d", settled, f.calls.Load())
	}
	f.reopen(t, false)
	again, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, change)
	before, marshalErr := json.Marshal(receipt)
	after, againErr := json.Marshal(again)
	if err != nil || marshalErr != nil || againErr != nil || !bytes.Equal(before, after) || f.calls.Load() != 2 {
		t.Fatalf("committed control replay lost priority over epoch checks: %s %s %v %v %v", before, after, err, marshalErr, againErr)
	}
}
