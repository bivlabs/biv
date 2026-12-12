package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/server"
)

func runEvents(t *testing.T, engine *core.Engine, id core.RunID) []core.Event {
	t.Helper()
	run, _, err := engine.Status(id)
	if err != nil {
		t.Fatal(err)
	}
	events := make([]core.Event, 0, run.Sequence)
	for sequence := uint64(1); sequence <= run.Sequence; sequence++ {
		_, event, err := engine.Event(id, sequence)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func TestGoalChecksRunWithoutAModelOffer(t *testing.T) {
	for _, prompt := range []string{"check-flow", "check-empty"} {
		t.Run(prompt, func(t *testing.T) {
			initialPath := t.TempDir() + ":" + os.Getenv("PATH")
			laterPath := t.TempDir() + ":" + os.Getenv("PATH")
			t.Setenv("PATH", initialPath)
			var mu sync.Mutex
			calls := map[string]int{}
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				mu.Lock()
				calls[in.RunID]++
				mu.Unlock()
				t.Setenv("PATH", laterPath)
				return provider.Turn{Text: "built"}, nil
			}}
			directory, err := os.MkdirTemp("/tmp", "goal-check-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(directory); err != nil {
					t.Error(err)
				}
			})
			config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: filepath.Join(directory, "core"), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			listener, release, err := server.Listen(config.Directory)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			ready, done := make(chan struct{}), make(chan error, 1)
			go func() {
				done <- (&server.Server{Engine: engine, Control: config.Control}).Serve(ctx, listener, func() error { close(ready); return nil })
			}()
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("goal core server did not stop")
				}
				if err := release(); err != nil {
					t.Error(err)
				}
			})
			select {
			case <-ready:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			input := request(t)
			input.Prompt, input.AllowExec = prompt, true
			input.Evidence = &evidence.Scope{Paths: []string{"task.txt"}}
			if err := os.WriteFile(filepath.Join(input.Workspace, "task.txt"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			spec := goalSpec(t, engine, input)
			spec.Commands = []core.GoalCommandGrant{{Argv: []string{"/usr/bin/printf", "checked"}},
				{Argv: []string{"/bin/sh", "-c", "echo 'task.txt:1: want changed'; exit 1"}}}
			admitted, err := engine.CreateGoal(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			held := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State != core.GoalActive })
			if prompt == "check-empty" {
				if held.State != core.GoalHeld || !strings.Contains(held.Reason, "1 to 64 checks") {
					t.Fatalf("an empty check decision was taken: %+v", held)
				}
				return
			}
			if held.State != core.GoalHeld || held.Reason != "fixture reviewed the engine checks" {
				t.Fatalf("the check flow ended with %+v", held)
			}
			var checkpoint struct {
				Build core.RunID `json:"build"`
			}
			if err := json.Unmarshal(held.Checkpoint, &checkpoint); err != nil || checkpoint.Build == "" {
				t.Fatalf("the fixture kept no Work run: %s %v", held.Checkpoint, err)
			}
			var checkRuns []core.Run
			for _, run := range engine.List() {
				if run.Request.Goal != nil && run.Request.Goal.ID == held.ID && run.Request.Goal.Purpose == "goal_check" {
					checkRuns = append(checkRuns, run)
				}
			}
			if len(checkRuns) != 1 || checkRuns[0].Request.Goal.CheckOf != checkpoint.Build ||
				len(checkRuns[0].Request.Checks) != 2 || checkRuns[0].State != core.Completed {
				t.Fatalf("the goal has check runs %+v", checkRuns)
			}
			checkRun := checkRuns[0]
			if checkRun.ExecutionPath == nil || *checkRun.ExecutionPath != initialPath {
				t.Fatalf("check recaptured PATH instead of inheriting the build: %+v", checkRun)
			}
			var exits []int
			for _, event := range runEvents(t, engine, checkRun.ID) {
				if event.Kind == "context_prefix" || event.Kind == "model_request" || event.Kind == "usage" {
					t.Fatalf("the check run prepared or used a model turn: %s", event.Kind)
				}
				if event.Kind == "command_finished" && event.Command != nil && event.Command.Receipt.ExitCode != nil {
					exits = append(exits, *event.Command.Receipt.ExitCode)
				}
				if event.Message != nil && event.Message.Role == provider.ToolRole && event.Message.IsError {
					var result struct {
						Exit  int    `json:"exit_code"`
						Error string `json:"tool_error"`
					}
					if err := json.Unmarshal([]byte(event.Message.Content), &result); err != nil ||
						result.Exit != 1 || !strings.Contains(result.Error, "status 1") {
						t.Fatalf("failed engine check lost its structured result: %s %v", event.Message.Content, err)
					}
				}
			}
			mu.Lock()
			checkCalls, buildCalls := calls[string(checkRun.ID)], calls[string(checkpoint.Build)]
			mu.Unlock()
			if len(exits) != 2 || exits[0] != 0 || exits[1] != 1 || checkCalls != 0 || buildCalls != 1 {
				t.Fatalf("the checks ran as %v with %d model calls (Work %d)", exits, checkCalls, buildCalls)
			}
			var review *core.ReviewRecord
			for _, event := range runEvents(t, engine, checkpoint.Build) {
				if event.Kind == "review_created" {
					review = event.Review
				}
			}
			if review == nil || len(review.Checks) != 2 {
				t.Fatalf("the Work run's review took no engine checks: %+v", review)
			}
			for _, check := range review.Checks {
				if check.Reference.RunID != checkRun.ID || check.Binding != "same_observed_state" {
					t.Fatalf("a reviewed engine check was not bound to the reviewed target: %+v", check)
				}
			}
		})
	}
}

func TestAGoalStartsFromASeededCheckpoint(t *testing.T) {
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}}
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Prompt = "seed-echo"
	spec := goalSpec(t, engine, input)
	bad := spec
	bad.RequestID, bad.Checkpoint = "create-bad", json.RawMessage(`[1]`)
	if _, err := engine.CreateGoal(t.Context(), bad); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a seed that is not an object was accepted: %v", err)
	}
	spec.Checkpoint = json.RawMessage(`{"phase":7}`)
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil || string(admitted.Goal.Checkpoint) != `{"phase":7}` {
		t.Fatalf("the seed was not kept: %v", err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	if held.State != core.GoalHeld || held.Reason != "seeded phase 7" {
		t.Fatalf("the policy did not start from the seed: %+v", held)
	}
}

func TestAGoalContinuesTheSourceRunItWasAdmittedWith(t *testing.T) {
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}}
	engine, config := servedGoalEngine(t, adapter)
	planRequest := request(t)
	planRequest.RequestID, planRequest.Auth = "agreed-plan", provider.OAuth
	plan, err := engine.Submit(t.Context(), planRequest)
	if err != nil {
		t.Fatal(err)
	}
	plan = endedRun(t, engine, plan.ID)
	input := request(t)
	input.Workspace, input.Prompt, input.SessionID = planRequest.Workspace, "source-plan", plan.SessionID
	spec := goalSpec(t, engine, input)
	for _, bad := range []struct {
		name    string
		sources []core.RunID
		want    error
	}{{"repeated", []core.RunID{plan.ID, plan.ID}, core.ErrInvalid}, {"missing", []core.RunID{"MISSINGRUN"}, core.ErrNotFound}} {
		refused := spec
		refused.RequestID, refused.SourceRuns = "refused-"+bad.name, bad.sources
		if _, err := engine.CreateGoal(t.Context(), refused); !errors.Is(err, bad.want) {
			t.Fatalf("%s source runs were admitted: %v", bad.name, err)
		}
	}
	spec.SourceRuns = []core.RunID{plan.ID}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	id, continued := strings.CutPrefix(held.Reason, "continued ")
	if held.State != core.GoalHeld || !continued {
		t.Fatalf("the policy did not continue its source run: %+v", held)
	}
	build, _, err := engine.Status(core.RunID(id))
	if err != nil {
		t.Fatal(err)
	}
	if build.SessionID != plan.SessionID || build.SessionIndex != plan.SessionIndex+1 || build.Request.SourceRunID != plan.ID ||
		build.Request.Goal == nil || build.Request.Goal.ID != goal.ID {
		t.Fatalf("the goal run did not continue the plan's session: %+v", build)
	}
}

func TestTheTurnAfterAnEngineCheckOnAnotherRouteKeepsItsRouteAndPairsItsInput(t *testing.T) {
	var mu sync.Mutex
	var leadInput []map[string]json.RawMessage
	transport := skillSelectionTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://chatgpt.com/backend-api/codex/responses" {
			return nil, fmt.Errorf("fixture reached %s", r.URL)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		var body struct {
			Input []map[string]json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		calls := map[string]bool{}
		for _, item := range body.Input {
			var id string
			if err := json.Unmarshal(item["call_id"], &id); item["call_id"] != nil && err != nil {
				return nil, err
			}
			switch string(item["type"]) {
			case `"function_call"`:
				calls[id] = true
			case `"function_call_output"`:
				if !calls[id] {
					return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": []string{"application/json"}},
						Body: io.NopCloser(strings.NewReader(`{"error":{"message":"No tool call found for function call output with call_id ` + id +
							`.","type":"invalid_request_error","param":"input","code":null}}`))}, nil
				}
			}
		}
		if strings.Contains(string(raw), "after-checks") {
			mu.Lock()
			leadInput = body.Input
			mu.Unlock()
		}
		event := `{"type":"response.completed","response":{"status":"completed","output":[{"id":"msg","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader("data: " + event + "\n\n"))}, nil
	})
	engine, config := servedGoalEngine(t, openai.New(&http.Client{Transport: transport}), func(config *core.Config) {
		config.Credentials = skillSelectionCredentials{}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "lead",
		Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "lead-model"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	planRequest := request(t)
	planRequest.RequestID, planRequest.Auth = "agreed-plan", provider.OAuth
	plan, err := engine.Submit(t.Context(), planRequest)
	if err != nil {
		t.Fatal(err)
	}
	if plan = endedRun(t, engine, plan.ID); plan.State != core.Completed {
		t.Fatalf("the plan did not complete: %+v", plan)
	}
	input := request(t)
	input.Workspace, input.SessionID, input.Prompt = planRequest.Workspace, plan.SessionID, "reroute-check"
	input.AllowExec, input.AllowRouteChange = true, true
	input.Evidence = &evidence.Scope{Paths: []string{"task.txt"}}
	if err := os.WriteFile(filepath.Join(input.Workspace, "task.txt"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	spec := goalSpec(t, engine, input)
	spec.SourceRuns, spec.ModelSlots = []core.RunID{plan.ID}, []string{"lead"}
	spec.Commands = []core.GoalCommandGrant{{Argv: []string{"/usr/bin/printf", "checked"}}}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	id, led := strings.CutPrefix(held.Reason, "lead ")
	if held.State != core.GoalHeld || !led {
		t.Fatalf("the turn after the engine check did not complete: %+v", held)
	}
	lead, _, err := engine.Status(core.RunID(id))
	if err != nil {
		t.Fatal(err)
	}
	var check core.Run
	for _, run := range engine.List() {
		if run.Request.Goal != nil && run.Request.Goal.ID == goal.ID && run.Request.Goal.Purpose == "goal_check" {
			check = run
		}
	}
	if lead.State != core.Completed || lead.SessionID != plan.SessionID || lead.Request.Model != "lead-model" ||
		check.SessionID != plan.SessionID || check.SessionIndex != lead.SessionIndex-1 || check.Request.Model != "fixture" {
		t.Fatalf("the relay did not put a check on the template route between two lead-slot turns: check %+v lead %+v", check, lead)
	}
	for _, event := range runEvents(t, engine, lead.ID) {
		if event.Kind == "context_route_changed" {
			t.Fatalf("a check without a model request moved the session's route: %+v", event.RouteChange)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	result := false
	for _, item := range leadInput {
		if string(item["type"]) == `"function_call_output"` {
			t.Fatalf("the lead was sent a tool output: %v", item)
		}
		var content []struct{ Text string }
		if string(item["role"]) == `"user"` && json.Unmarshal(item["content"], &content) == nil && len(content) > 0 {
			result = result || strings.HasPrefix(content[0].Text, "[engine result check-1]\n") && strings.Contains(content[0].Text, `"output":"checked"`)
		}
	}
	if !result {
		t.Fatalf("the lead did not see the check result: %v", leadInput)
	}
}

func TestAGoalPolicyReadsItsRunsWhateverTheirMemoryScope(t *testing.T) {
	lead := graphLead(t, core.GraphRequest{RequestID: "relay", Nodes: []core.GraphNode{goalNode("w1", "work", false)}})
	engine, config := servedGoalEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "relay-all-memory" {
			return lead(in), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	planRequest := request(t)
	planRequest.RequestID, planRequest.Auth, planRequest.MemoryScope = "agreed-plan", provider.OAuth, "all"
	plan, err := engine.Submit(t.Context(), planRequest)
	if err != nil {
		t.Fatal(err)
	}
	plan = endedRun(t, engine, plan.ID)
	input := request(t)
	input.Workspace, input.Prompt, input.Mode, input.Timeout = planRequest.Workspace, "relay-all-memory", "plan", 600
	input.MaxTurns, input.MaxTasks, input.TaskTurns, input.MemoryScope = 8, 8, 16, "all"
	spec := goalSpec(t, engine, input)
	spec.SourceRuns = []core.RunID{plan.ID}
	spec.Limits.Runs, spec.Limits.ModelCalls = 16, 64
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	id, read := strings.CutPrefix(held.Reason, "read ")
	if held.State != core.GoalHeld || !read {
		t.Fatalf("the policy could not read its runs: %+v", held)
	}
	child, _, err := engine.Status(core.RunID(id))
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := engine.Status(child.ParentRunID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Request.MemoryScope != "all" || parent.Request.MemoryScope != "all" ||
		parent.Request.Goal == nil || parent.Request.Goal.ID != goal.ID {
		t.Fatalf("the relay did not use user memory: lead %+v child %+v", parent.Request, child.Request)
	}
}

func servedGoalEngine(t *testing.T, adapter provider.Backend, configure ...func(*core.Config)) (*core.Engine, core.Config) {
	t.Helper()
	directory := shortFixtureDir(t, "goal-source-")
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: filepath.Join(directory, "core"), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	for _, change := range configure {
		change(&config)
	}
	engine, err := newTestEngine(t, t.Context(), fixtureConfig(t, config))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	listener, release, err := server.Listen(config.Directory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- (&server.Server{Engine: engine, Control: config.Control}).Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("goal core server did not stop")
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return engine, config
}

func endedRun(t *testing.T, engine *core.Engine, id core.RunID) core.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		run, _, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("run %s did not end", id)
		}
	}
}
