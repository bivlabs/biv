package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func rejectedDelegation(t *testing.T, tool, id string) provider.ToolCall {
	t.Helper()
	task := core.TaskRequest{RequestID: id, Prompt: "Try this wording " + id, Mode: "work", AllowWrite: true, MaxTurns: 1, Timeout: 1}
	var input any = task
	switch tool {
	case "task_team":
		input = core.TeamRequest{RequestID: "team-" + id, Tasks: []core.TaskRequest{task}}
	case "task_graph":
		input = core.GraphRequest{RequestID: "graph-" + id, Nodes: []core.GraphNode{{Task: task}}}
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: "call-" + id, Name: tool, Arguments: raw}
}

func admissions(t *testing.T, e *core.Engine, run core.Run) []core.GraphAdmissionFailure {
	t.Helper()
	_, events, _, err := e.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []core.GraphAdmissionFailure
	for _, ev := range events {
		if ev.GraphAdmission != nil {
			out = append(out, *ev.GraphAdmission)
		}
	}
	return out
}

func TestAdmissionProgressStopsBeforeNextTool(t *testing.T) {
	for _, tool := range []string{"task_spawn", "task_team", "task_graph"} {
		t.Run(tool, func(t *testing.T) {
			calls := []provider.ToolCall{}
			for i := range 4 {
				calls = append(calls, rejectedDelegation(t, tool, fmt.Sprint(i)))
			}
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{ToolCalls: calls}, nil
			}})
			input := request(t)
			input.MaxTasks = 2
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			run = completed(t, engine, run.ID)
			got := admissions(t, engine, run)
			if run.State != core.Failed || run.Failure == nil || run.Failure.Category != "no_progress" ||
				run.Request.Goal != nil || !strings.Contains(run.Error, "grants") || len(got) != 3 || len(engine.List()) != 1 {
				t.Fatalf("unsuccessful delegation did not stop before fourth call: state=%s failure=%+v error=%s receipts=%d", run.State, run.Failure, run.Error, len(got))
			}
			for i, a := range got {
				if a.ExecutionStarted || a.Repeated != i+1 || a.Blocked != (i == 2) || a.Fingerprint == "" ||
					a.Fingerprint != got[0].Fingerprint || i > 0 && a.RequestSHA256 == got[i-1].RequestSHA256 {
					t.Fatalf("attempt %d: %+v", i+1, a)
				}
			}
		})
	}
}

func TestAdmissionProgressContinuationAndRestart(t *testing.T) {
	input := request(t)
	input.MaxTasks = 1
	var n atomic.Int32
	cfg := core.Config{Directory: t.TempDir(), Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[len(in.Messages)-1].Role == provider.ToolRole {
				return provider.Turn{Text: "Waiting for correction."}, nil
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{rejectedDelegation(t, "task_team", fmt.Sprint(n.Add(1)))}}, nil
		}},
	}}
	for i, count := range []int{1, 2, 3, 3, 1} {
		engine, err := newTestEngine(t, t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		input.RequestID, input.Prompt = fmt.Sprintf("turn-%d", i), fmt.Sprintf("Continue with different wording %d", i)
		if i == 4 {
			input.OwnerInput = &core.OwnerInput{}
		}
		run, submitErr := engine.Submit(t.Context(), input)
		if submitErr != nil {
			t.Fatal(submitErr)
		}
		run = completed(t, engine, run.ID)
		got := admissions(t, engine, run)
		if err := engine.Close(); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Repeated != count || got[0].Blocked != (count == 3) ||
			count == 3 && (run.Failure == nil || run.Failure.Category != "no_progress") ||
			count < 3 && run.State != core.Completed {
			t.Fatalf("session turn %d lost its admission boundary after reopen: %s %s %+v", i, run.State, run.Error, got)
		}
		input.SessionID = run.SessionID
	}
}

func TestAdmissionProgressPolicyFixture(t *testing.T) {
	if !slices.Contains(os.Args, "admission-relay-fixture") {
		return
	}
	var in core.GoalPolicyInput
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		t.Fatal(err)
	}
	req := in.Goal.Spec.Template
	req.Mode, req.Evidence = "plan", nil
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	decision := core.GoalDecision{Kind: "submit", Payload: raw, Sequence: in.Goal.Sequence, PolicySHA: in.Goal.Policy.SHA256}
	if err := json.NewEncoder(os.Stdout).Encode(decision); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestAdmissionProgressHoldsFreshGoalLeadsWithoutRepair(t *testing.T) {
	var n atomic.Int32
	var source string
	engine := goalGraphEngine(t, func(in provider.Input) provider.Turn {
		if len(in.Messages) != 1 {
			return provider.Turn{Text: "Could not start this graph."}
		}
		id := fmt.Sprint(n.Add(1))
		body, err := json.Marshal(core.GraphRequest{RequestID: "graph-" + id, Nodes: []core.GraphNode{goalNode("writer-"+id, "work", true)}})
		if err != nil {
			t.Fatal(err)
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "try-" + id, Name: "task_graph", Arguments: body}}}
	}, writeOnce)
	goal := startGoalLead(t, engine, func(spec *core.GoalSpec) {
		spec.Policy.Args = []string{"-test.run=^TestAdmissionProgressPolicyFixture$", "--", "admission-relay-fixture"}
		source = filepath.Join(spec.Template.Workspace, "source.txt")
		if err := os.WriteFile(source, []byte(strings.Repeat("x", evidence.MaxFileBytes+1)), 0600); err != nil {
			t.Fatal(err)
		}
	})
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	if held.State != core.GoalHeld || held.Progress == nil || held.Progress.Stop != core.GoalStopNoProgress ||
		held.Usage.Repairs != 0 || held.Usage.Runs != 3 || !strings.Contains(held.Reason, "source.txt") {
		t.Fatalf("fresh leads escaped the evidence stop: %s %s progress=%+v usage=%+v", held.State, held.Reason, held.Progress, held.Usage)
	}
	for _, run := range engine.List() {
		if run.ParentRunID != "" {
			t.Fatalf("a rejected graph started a child: %s", run.ID)
		}
	}
	changeGoal(t, engine, held, "resume")
	again := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	if again.State != core.GoalHeld || again.Progress == nil || again.Progress.Stop != core.GoalStopNoProgress || again.Usage.Runs != 6 {
		t.Fatalf("resume did not establish one new control boundary: %s %s %+v", again.State, again.Reason, again.Usage)
	}
}
