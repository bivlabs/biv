package core_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestForkAdmissionRejectsInvalidReferencesAndRoutesBeforeExecution(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	source := submitForkRun(t, engine, input)
	for _, tc := range []struct {
		name   string
		change func(*core.Request)
		want   error
	}{
		{"missing", func(r *core.Request) { r.Fork.RunID = "absent" }, core.ErrNotFound},
		{"empty", func(r *core.Request) { r.Fork.RunID = "" }, core.ErrInvalid},
		{"malformed", func(r *core.Request) { r.Fork.RunID = "../source" }, core.ErrInvalid},
		{"zero", func(r *core.Request) { r.Fork.Sequence = 0 }, core.ErrInvalid},
		{"future", func(r *core.Request) { r.Fork.Sequence = source.Sequence + 1 }, core.ErrInvalid},
		{"session", func(r *core.Request) { r.SessionID = source.SessionID }, core.ErrInvalid},
		{"workspace", func(r *core.Request) { r.Workspace = t.TempDir() }, core.ErrConflict},
		{"provider", func(r *core.Request) { r.Provider = provider.Anthropic }, core.ErrConflict},
		{"auth", func(r *core.Request) { r.Auth = provider.OAuth }, core.ErrConflict},
		{"model", func(r *core.Request) { r.Model = "other" }, core.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := input
			candidate.RequestID = "rejected"
			candidate.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
			tc.change(&candidate)
			if _, err := engine.Submit(t.Context(), candidate); !errors.Is(err, tc.want) {
				t.Fatalf("admission: got %v, want %v", err, tc.want)
			}
		})
	}
	if calls.Load() != 1 || len(engine.List()) != 1 {
		t.Fatal("invalid reference started execution")
	}
	input.RequestID = "branch"
	input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
	branch := submitForkRun(t, engine, input)
	original := *input.Fork
	input.Fork.Sequence = 1
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("request pointer mutation changed durable reference: %v", err)
	}
	input.Fork = &original
	if repeated, err := engine.Submit(t.Context(), input); err != nil || repeated.ID != branch.ID || calls.Load() != 2 {
		t.Fatalf("identical fork retry executed again: %+v %v", repeated, err)
	}
}

func TestForkDepthAllowsSixteenSourceChainsAndRejectsSeventeenth(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	source := submitForkRun(t, engine, input)
	for depth := 1; depth <= 16; depth++ {
		input.RequestID = fmt.Sprintf("fork-%d", depth)
		input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
		source = submitForkRun(t, engine, input)
	}
	input.RequestID = "continued-at-limit"
	input.SessionID, input.Fork = source.SessionID, nil
	source = submitForkRun(t, engine, input)
	input.RequestID, input.SessionID = "too-deep", ""
	input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("unbounded ancestry accepted: %v", err)
	}
	if calls.Load() != 18 || len(engine.List()) != 18 {
		t.Fatal("over-depth submission started execution")
	}
}

func TestForkChildrenUseOnlyTheirOwnContextAndCannotBeSources(t *testing.T) {
	childInput := make(chan provider.Input, 1)
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch in.Messages[len(in.Messages)-1].Content {
		case "coordinator":
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		case "child":
			childInput <- in
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	source := submitForkRun(t, engine, input)
	input.RequestID, input.Prompt = "coordinator", "coordinator"
	input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
	input.MaxTasks, input.TaskTurns = 1, 1
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{
		RequestID: "child", Prompt: "child", MaxTurns: 1, MaxTokens: 64, Timeout: 10})
	if err != nil || child.Request.Fork != nil || child.ParentRunID != parent.ID {
		t.Fatalf("child independently inherited fork: %+v %v", child, err)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	assertForkMessages(t, forkInput(t, childInput, "child"), []string{"child"})
	input.RequestID, input.Prompt = "child-source", "rejected"
	input.Fork = &core.ForkReference{RunID: child.ID, Sequence: 1}
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("child accepted as a fork source: %v", err)
	}
}
