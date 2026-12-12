package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCredentialLeaseCoversGoalPauseAndRejectsChangedAccountOnResume(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		if calls.Add(1) != 1 {
			return provider.Turn{}, errors.New("changed-account goal reached a second model call")
		}
		close(entered)
		select {
		case <-release:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	engine, auth, directory := boundEngine(t, adapter)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := request(t)
	input.Prompt = "hold-after-submit"
	spec := goalSpec(t, engine, input)
	admission, err := engine.CreateGoal(ctx, spec)
	if err != nil || admission.Goal.Spec.Template.AuthBindingID == "" {
		t.Fatal("goal admission did not pin a binding", err)
	}
	select {
	case <-auth.released:
	case <-ctx.Done():
		t.Fatal("goal creation retained a paused credential lease")
	}
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admission.Goal, "resume")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("goal did not reach the controlled provider")
	}
	state, err := auth.Status(ctx, provider.OpenAI, provider.OAuth)
	if err != nil || state.ActiveUses != 2 {
		t.Fatalf("goal and run did not retain their credential use: %+v %v", state, err)
	}
	change := access.ChangeInput{RequestID: "goal-replace", Provider: provider.OpenAI, Mode: provider.OAuth,
		ExpectedRevision: state.Revision, Operation: access.Set,
		Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "replacement-oauth", RefreshToken: "replacement-refresh"}}
	goal = changeGoal(t, engine, goal, "pause")
	if _, err := auth.Change(ctx, change); !errors.Is(err, access.ErrInUse) {
		t.Fatalf("pause replaced an account while its admitted run was active: %v", err)
	}
	close(release)
	for range 2 {
		select {
		case <-auth.released:
		case <-ctx.Done():
			t.Fatal("paused goal or settled run retained a lease")
		}
	}
	if _, err := auth.Change(ctx, change); err != nil {
		t.Fatal(err)
	}
	goal, err = engine.Goal(ctx, goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, goal, "resume")
	held, err := engine.Goal(ctx, goal.ID)
	if err != nil || held.State != core.GoalHeld || held.Usage.ModelCalls != 1 || calls.Load() != 1 {
		t.Fatalf("resume crossed account identity: state=%s calls=%d err=%v", held.State, calls.Load(), err)
	}
}

func TestCredentialLeaseReleasesBothWaitingAndRunningGraphNodes(t *testing.T) {
	child := make(chan struct{})
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		switch input.Messages[0].Content {
		case "parent":
		case "first":
			close(child)
		default:
			t.Error("dependent graph node ran after cancellation")
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	engine, auth, _ := boundEngine(t, adapter)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := request(t)
	input.Prompt, input.MaxTasks, input.TaskTurns = "parent", 2, 2
	parent, err := engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	task := core.TaskRequest{RequestID: "first", Prompt: "first", Mode: "plan", MaxTurns: 1, MaxTokens: 100, Timeout: 10}
	second := task
	second.RequestID, second.Prompt = "second", "second"
	receipt, err := engine.SubmitGraph(ctx, parent.ID, core.GraphRequest{RequestID: "graph",
		Nodes: []core.GraphNode{{Task: task}, {Task: second, After: []string{"first"}}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-child:
	case <-ctx.Done():
		t.Fatal("first graph node did not start")
	}
	if _, err := engine.CancelGraph(ctx, parent.ID, receipt.Graph.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-auth.released:
		case <-ctx.Done():
			t.Fatal("cancelled graph retained a credential lease")
		}
	}
	state, err := auth.Status(ctx, provider.OpenAI, provider.APIKey)
	if err != nil || state.ActiveUses != 1 {
		t.Fatalf("graph cancellation released the wrong owners: %+v %v", state, err)
	}
	if err := engine.Cancel(parent.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-auth.released:
	case <-ctx.Done():
		t.Fatal("cancelled parent retained a lease")
	}
	if _, err := auth.Change(ctx, access.ChangeInput{RequestID: "after-graph", Provider: provider.OpenAI, Mode: provider.APIKey,
		ExpectedRevision: state.Revision, Operation: access.Delete}); err != nil {
		t.Fatal("finished graph prevented logout", err)
	}
}
