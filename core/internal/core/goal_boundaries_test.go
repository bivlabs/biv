package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalAskPolicyCommandWaitsForExactOperatorDecision(t *testing.T) {
	for _, decision := range []string{"approve", "deny", "stop"} {
		t.Run(decision, func(t *testing.T) {
			var calls atomic.Int32
			adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "command", Name: "run_command",
						Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","printf approved > marker"],"timeout_seconds":5}`)}}}, nil
				}
				return provider.Turn{Text: "The action outcome is recorded."}, nil
			}}
			engine := goalFixtureEngine(t, adapter)
			input := request(t)
			input.Prompt, input.AllowExec, input.ApprovalPolicy = "hold-after-submit", true, "ask"
			spec := goalSpec(t, engine, input)
			admitted, err := engine.CreateGoal(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			running := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.Operation != nil && g.Operation.RunID != "" })
			event := runEvent(t, engine, running.Operation.RunID, func(e core.Event) bool { return e.Kind == "approval_requested" })
			activity, err := engine.GoalActivity(t.Context(), running.ID)
			if err != nil || len(activity.PendingDecisions) != 1 ||
				activity.PendingDecisions[0].Kind != "approval" ||
				activity.PendingDecisions[0].Source.RunID != event.RunID ||
				activity.PendingDecisions[0].Source.Sequence != event.Sequence ||
				activity.PendingDecisions[0].ActionSHA256 != event.Approval.SHA256 {
				t.Fatalf("agent handoff lost the exact pending action: %+v %v", activity, err)
			}
			path := filepath.Join(input.Workspace, "marker")
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("goal command ran without a decision: %v", err)
			}
			if decision == "stop" {
				changeGoal(t, engine, running, "stop")
			} else {
				if _, err := engine.DecideApproval(t.Context(), running.Operation.RunID, approvalInput(event, decision)); err != nil {
					t.Fatal(err)
				}
			}
			final := waitGoal(t, engine, running.ID, func(g core.Goal) bool { return g.Operation == nil && g.State != core.GoalActive })
			data, readErr := os.ReadFile(path)
			if decision == "approve" {
				if readErr != nil || string(data) != "approved" {
					t.Fatalf("exact approved action did not execute: %q %v", data, readErr)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				t.Fatalf("denied or stopped action executed: %q %v", data, readErr)
			}
			if final.State == core.GoalComplete {
				t.Fatal("an action decision was mistaken for goal acceptance")
			}
			activity, err = engine.GoalActivity(t.Context(), running.ID)
			if err != nil || len(activity.PendingDecisions) != 0 {
				t.Fatalf("settled or expired decision still reported pending: %+v %v", activity, err)
			}
			if decision == "stop" {
				run, _, _, err := engine.Snapshot(running.Operation.RunID, 0)
				if err != nil || run.State != core.Cancelled {
					t.Fatalf("goal stop did not cancel its pending action: %+v %v", run, err)
				}
			}
		})
	}
}

func TestGoalChildrenShareTheAttemptBudgetAndDeadline(t *testing.T) {
	var calls atomic.Int32
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if input.Messages[0].Content == "child" {
			return provider.Turn{Text: "Child result"}, nil
		}
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "delegate", Name: "task_spawn",
				Arguments: json.RawMessage(`{"request_id":"child","prompt":"child","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":64,"timeout_seconds":5}`)}}}, nil
		}
		return provider.Turn{Text: "Root result"}, nil
	}}
	engine := goalFixtureEngine(t, adapter)
	input := request(t)
	input.Prompt, input.Timeout, input.MaxTasks, input.TaskTurns = "hold-after-submit", 600, 1, 1
	spec := goalSpec(t, engine, input)
	spec.Limits.ModelCalls = 2
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	final := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	runs := engine.List()
	if calls.Load() != 2 || final.Usage.ModelCalls != 2 || final.Usage.Runs != 2 || len(runs) != 2 {
		t.Fatalf("child escaped the aggregate budget: calls=%d goal=%+v runs=%+v", calls.Load(), final.Usage, runs)
	}
	children := 0
	for _, run := range runs {
		if run.Request.Goal == nil || run.Request.Goal.ID != final.ID || run.DeadlineAt == nil || run.DeadlineAt.After(spec.Limits.Deadline) {
			t.Fatalf("goal lineage or deadline was not inherited: %+v", run)
		}
		if run.ParentRunID != "" {
			children++
		} else if !run.DeadlineAt.Equal(spec.Limits.Deadline) {
			t.Fatalf("root timeout exceeded its earlier aggregate deadline: %s vs %s", run.DeadlineAt, spec.Limits.Deadline)
		}
	}
	if children != 1 {
		t.Fatalf("expected one actually admitted child, got %d", children)
	}
}

func TestAGoalLeadHandsWritingWorkWithinTheGoalsGrants(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write bool
	}{{"granted", true}, {"not granted", false}} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
				if input.Messages[0].Content == "child" {
					return provider.Turn{Text: "Child result"}, nil
				}
				if len(input.Messages) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "delegate", Name: "task_spawn",
						Arguments: json.RawMessage(`{"request_id":"child","prompt":"child","batch":2,"mode":"work","allow_write":true,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":0,"timeout_seconds":60}`)}}}, nil
				}
				return provider.Turn{Text: "Root result"}, nil
			}}
			engine := goalFixtureEngine(t, adapter)
			input := request(t)
			input.Prompt, input.Mode, input.Timeout, input.MaxTasks, input.TaskTurns = "lead-hold", "plan", 600, 1, 1
			input.AllowWrite, input.AllowExec, input.Evidence = false, false, &evidence.Scope{Paths: []string{"."}}
			spec := goalSpec(t, engine, input)
			spec.Grants.Write = tc.write
			admitted, err := engine.CreateGoal(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
			var lead, child *core.Run
			for _, run := range engine.List() {
				if run.ParentRunID != "" {
					child = &run
				} else {
					lead = &run
				}
			}
			if lead == nil || lead.Request.Mode != "plan" || lead.Request.AllowWrite {
				t.Fatalf("the lead is not read-only: %+v", lead)
			}
			if !tc.write {
				if child != nil {
					t.Fatalf("a writing child was admitted without the goal's write grant: %+v", child.Request)
				}
				return
			}
			if child == nil || child.Request.Mode != "work" || !child.Request.AllowWrite {
				t.Fatalf("the lead could not hand writing work within the goal's grants: %+v", child)
			}
			if child.Request.Evidence == nil || !reflect.DeepEqual(child.Request.Evidence.Paths, []string{"."}) {
				t.Fatalf("the build child lacks the goal's evidence scope: %+v", child.Request.Evidence)
			}
			if lead.Request.Instructions == spec.Template.Instructions || child.Request.Instructions != spec.Template.Instructions {
				t.Fatalf("the build child took the lead's instructions: lead %q child %q", lead.Request.Instructions, child.Request.Instructions)
			}
			if child.TaskRequest == nil || child.TaskRequest.Batch != 2 {
				t.Fatalf("the child's task request lost its batch: %+v", child.TaskRequest)
			}
		})
	}
}

func TestAParentContinuesItsEndedChildInTheChildsSession(t *testing.T) {
	var sawHistory atomic.Bool
	spawn := func(id, prompt, extra string) provider.Turn {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "task_spawn", Arguments: json.RawMessage(
			`{"request_id":"` + id + `","prompt":"` + prompt + `",` + extra + `"mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":0,"timeout_seconds":60}`)}}}
	}
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		switch {
		case input.Messages[len(input.Messages)-1].Content == "again":
			for _, message := range input.Messages {
				if message.Content == "First result" {
					sawHistory.Store(true)
				}
			}
			return provider.Turn{Text: "Again result"}, nil
		case input.Messages[0].Content == "first":
			return provider.Turn{Text: "First result"}, nil
		}
		var results []string
		for _, message := range input.Messages {
			if message.Role == "tool" {
				results = append(results, message.Content)
			}
		}
		child := ""
		if len(results) > 0 {
			_, rest, _ := strings.Cut(results[0], `"id":"`)
			child, _, _ = strings.Cut(rest, `"`)
		}
		switch len(results) {
		case 0:
			return spawn("a", "first", ""), nil
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait", Name: "task_wait",
				Arguments: json.RawMessage(`{"id":"` + child + `"}`)}}}, nil
		case 2:
			return spawn("b", "again", `"continue_run_id":"`+child+`",`), nil
		case 3:
			return spawn("c", "self", `"continue_run_id":"`+string(input.RunID)+`",`), nil
		}
		return provider.Turn{Text: "Root result"}, nil
	}}
	engine := goalFixtureEngine(t, adapter)
	input := request(t)
	input.Timeout, input.MaxTurns, input.MaxTasks, input.TaskTurns = 600, 8, 3, 4
	root, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if root = endedRun(t, engine, root.ID); root.State != core.Completed {
		t.Fatalf("the parent did not finish: %+v", root)
	}
	var first, again *core.Run
	for _, run := range engine.List() {
		switch {
		case run.ParentRunID == root.ID && run.SessionIndex == 1:
			first = &run
		case run.ParentRunID == root.ID:
			again = &run
		}
	}
	if first == nil || again == nil || again.SessionID != first.SessionID || again.SessionIndex != 2 || !sawHistory.Load() {
		t.Fatalf("the child was not continued in its session: first %+v again %+v history %v", first, again, sawHistory.Load())
	}
	refused := false
	for _, event := range runEvents(t, engine, root.ID) {
		if data, err := json.Marshal(event); err == nil && strings.Contains(string(data), core.ErrConflict.Error()) {
			refused = true
		}
	}
	if !refused {
		t.Fatal("continuing a run that is not this run's child was not refused as a conflict")
	}
}

func TestALaterRunOfTheSessionContinuesAnEarlierRunsChild(t *testing.T) {
	var sawHistory atomic.Bool
	spawn := func(id, prompt, extra string) provider.Turn {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "task_spawn", Arguments: json.RawMessage(
			`{"request_id":"` + id + `","prompt":"` + prompt + `",` + extra + `"mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":0,"timeout_seconds":60}`)}}}
	}
	childID := func(result string) string {
		_, rest, _ := strings.Cut(result, `"id":"`)
		id, _, _ := strings.Cut(rest, `"`)
		return id
	}
	wait := func(id string) provider.Turn {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait-" + id, Name: "task_wait", Arguments: json.RawMessage(`{"id":"` + id + `"}`)}}}
	}
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		switch {
		case input.Messages[len(input.Messages)-1].Content == "again":
			for _, message := range input.Messages {
				if message.Content == "First result" {
					sawHistory.Store(true)
				}
			}
			return provider.Turn{Text: "Again result"}, nil
		case input.Messages[0].Content == "first":
			return provider.Turn{Text: "First result"}, nil
		case strings.HasPrefix(input.Messages[0].Content, "other:"):
			if len(input.Messages) == 1 {
				return spawn("c", "stranger", `"continue_run_id":"`+strings.TrimPrefix(input.Messages[0].Content, "other:")+`",`), nil
			}
			return provider.Turn{Text: "Other result"}, nil
		}
		start, first := 0, ""
		for i, message := range input.Messages {
			if message.Content == "one" || message.Content == "two" {
				start = i
			}
			if message.Role == "tool" && first == "" {
				first = childID(message.Content)
			}
		}
		var results []string
		for _, message := range input.Messages[start:] {
			if message.Role == "tool" {
				results = append(results, message.Content)
			}
		}
		switch prompt := input.Messages[start].Content; {
		case prompt == "one" && len(results) == 0:
			return spawn("a", "first", ""), nil
		case prompt == "two" && len(results) == 0:
			return spawn("b", "again", `"continue_run_id":"`+first+`",`), nil
		case len(results) == 1:
			return wait(childID(results[0])), nil
		}
		return provider.Turn{Text: "Turn result"}, nil
	}}
	engine := goalFixtureEngine(t, adapter)
	base := request(t)
	base.Timeout, base.MaxTurns, base.MaxTasks, base.TaskTurns = 600, 8, 3, 4
	submit := func(prompt string, session core.SessionID) core.Run {
		t.Helper()
		input := base
		input.RequestID, input.Prompt, input.SessionID = "turn-"+strings.ReplaceAll(prompt, ":", "-"), prompt, session
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		return endedRun(t, engine, run.ID)
	}
	one := submit("one", "")
	two := submit("two", one.SessionID)
	if one.State != core.Completed || two.State != core.Completed || two.SessionID != one.SessionID {
		t.Fatalf("the two turns did not finish in one session: %+v %+v", one, two)
	}
	var first, again *core.Run
	for _, run := range engine.List() {
		switch run.ParentRunID {
		case one.ID:
			first = &run
		case two.ID:
			again = &run
		}
	}
	if first == nil || again == nil || again.SessionID != first.SessionID || again.SessionIndex != 2 || !sawHistory.Load() {
		t.Fatalf("the later turn did not continue the earlier turn's child: first %+v again %+v history %v", first, again, sawHistory.Load())
	}
	other := submit("other:"+string(again.ID), "")
	refused := false
	for _, event := range runEvents(t, engine, other.ID) {
		if data, err := json.Marshal(event); err == nil && strings.Contains(string(data), core.ErrConflict.Error()) {
			refused = true
		}
	}
	if !refused {
		t.Fatal("a run of another session continued the child")
	}
}

func TestAGoalChildRunsOnTheGoalsModelSlot(t *testing.T) {
	for _, slot := range []string{"build", "plan", "capped", "team", "signed-out"} {
		t.Run(slot, func(t *testing.T) {
			task := func(id, name string) string {
				return `{"request_id":"` + id + `","prompt":"child","model_slot":"` + name + `","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":0,"timeout_seconds":60}`
			}
			spawn := func(id, name string) provider.Turn {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "task_spawn", Arguments: json.RawMessage(task(id, name))}}}
			}
			adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
				switch {
				case input.Messages[0].Content == "child":
					return provider.Turn{Text: "Child result"}, nil
				case len(input.Messages) == 1 && slot == "team":
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "team", Name: "task_team",
						Arguments: json.RawMessage(`{"request_id":"team","tasks":[` + task("one", "build") + `,` + task("two", "build") + `]}`)}}}, nil
				case len(input.Messages) == 1 && (slot == "capped" || slot == "signed-out"):
					return spawn("child", "build"), nil
				case len(input.Messages) == 1:
					return spawn("child", slot), nil
				case len(input.Messages) == 3 && slot == "capped":
					return spawn("second", "build"), nil
				}
				return provider.Turn{Text: "Root result"}, nil
			}}
			engine := goalFixtureEngine(t, adapter)
			route := modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture-build"}
			if slot == "signed-out" {
				route = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-build"}
				engine.SetOAuthBackend(provider.Anthropic, claudeCode{adapter, claudeLogin(provider.ErrCredentials)})
			}
			if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "build", Primary: route, SwitchAt: 20, StopAt: 3}}); err != nil {
				t.Fatal(err)
			}
			input := request(t)
			input.Prompt, input.Timeout, input.MaxTasks, input.TaskTurns = "hold-after-submit", 600, 2, 1
			if slot == "team" {
				input.TaskTurns = 2
			}
			spec := goalSpec(t, engine, input)
			spec.ModelSlots = []string{"build"}
			if slot == "capped" || slot == "team" {
				spec.Limits.SlotTasks = map[string]int{"build": 1}
			}
			admitted, err := engine.CreateGoal(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
			var root, child *core.Run
			for _, run := range engine.List() {
				if run.ParentRunID != "" {
					child = &run
				} else {
					root = &run
				}
			}
			if root == nil || root.Request.Model != "fixture" {
				t.Fatalf("the goal's run left its route: %+v", root)
			}
			refusedWith := func(text string) bool {
				for _, event := range runEvents(t, engine, root.ID) {
					if data, err := json.Marshal(event); err == nil && strings.Contains(string(data), text) {
						return true
					}
				}
				return false
			}
			if slot == "plan" {
				if child != nil || !refusedWith(core.ErrConflict.Error()) {
					t.Fatalf("a slot the goal does not list was not refused as a conflict: %+v", child)
				}
				return
			}
			if slot == "team" {
				if children := len(engine.List()) - 1; children != 0 || !refusedWith("at most 1 tasks on model slot") {
					t.Fatalf("one team passed the goal's slot cap: %d children", children)
				}
				return
			}
			if slot == "signed-out" {
				if child != nil {
					t.Fatalf("a goal's child ran on a slot without a usable sign-in: %+v", child)
				}
				toolResultHolds(t, engine, root.ID, "child", `"refused":"slot_unavailable"`, `"reason":"claude_code_signed_out"`, `"tool_error"`)
				return
			}
			if children := len(engine.List()) - 1; slot == "capped" && (children != 1 || !refusedWith("at most 1 tasks on model slot")) {
				t.Fatalf("a child past the slot cap was not refused: %d children", children)
			}
			if child == nil || child.Request.ModelSlot != "build" || child.Request.Model != "fixture-build" ||
				child.Request.Auth != provider.OAuth || child.Request.ModelChoice == nil {
				t.Fatalf("the child did not run on the goal's slot: %+v", child)
			}
		})
	}
}
