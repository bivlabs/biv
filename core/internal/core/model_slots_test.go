package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func slotEngine(t *testing.T) (*core.Engine, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var models []string
	answer := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		mu.Lock()
		models = append(models, in.Model)
		mu.Unlock()
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: answer, provider.Anthropic: answer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "build",
		Primary:  modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol", Effort: "medium"},
		Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"},
		SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	return engine, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), models...)
	}
}

func slotRequest(t *testing.T, id string) core.Request {
	t.Helper()
	input := request(t)
	input.RequestID, input.ModelSlot = id, "build"
	input.Provider, input.Auth, input.Model = "", "", ""
	return input
}

func planUsed(t *testing.T, engine *core.Engine, name string, used float64, reset time.Time) {
	t.Helper()
	if err := engine.Quota.Record(quota.Status{Provider: name, Auth: "oauth", ObservedAt: time.Now().UTC(), Source: "query",
		Windows: []quota.Window{{Name: "seven_day", UsedPercent: used, ResetAt: &reset}}}); err != nil {
		t.Fatal(err)
	}
}

func TestAModelSlotPicksItsRouteFromPlanLimits(t *testing.T) {
	later, earlier := time.Now().Add(3*time.Hour).UTC(), time.Now().Add(-time.Hour).UTC()
	for _, tc := range []struct {
		name                     string
		openai, anthropic        float64
		openaiReset              time.Time
		model, candidate, reason string
	}{
		{"unknown plans keep the primary", -1, -1, later, "gpt-6.1-sol", "primary", "primary"},
		{"a low primary yields to a fuller fallback", 85, 40, later, "claude-sonnet-5-5", "fallback", "primary_low"},
		{"a low primary stays when the fallback has less", 85, 90, later, "gpt-6.1-sol", "primary", "primary"},
		{"a primary at the stop line is not used", 98, 50, later, "claude-sonnet-5-5", "fallback", "primary_stopped"},
		{"a window past its reset counts as unused", 98, 50, earlier, "gpt-6.1-sol", "primary", "primary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, models := slotEngine(t)
			if tc.openai >= 0 {
				planUsed(t, engine, "openai", tc.openai, tc.openaiReset)
				planUsed(t, engine, "anthropic", tc.anthropic, later)
			}
			run, err := engine.Submit(t.Context(), slotRequest(t, "slot"))
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			choice := final.Request.ModelChoice
			if final.State != core.Completed || final.Request.Model != tc.model || choice == nil || choice.Slot != "build" ||
				choice.Candidate != tc.candidate || choice.Reason != tc.reason || strings.Join(models(), ",") != tc.model {
				t.Fatalf("ran %s on %s with %+v; the model saw %v", final.State, final.Request.Model, choice, models())
			}
		})
	}
}

func TestAModelSlotCountsOnlyThePlanWindowsOfItsModel(t *testing.T) {
	engine, models := slotEngine(t)
	astra := &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.2-astra"}
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{
		{Name: "lead", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5"},
			Fallback: astra, SwitchAt: 20, StopAt: 3},
		{Name: "consult", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-fable-5-2"},
			Fallback: astra, SwitchAt: 20, StopAt: 3},
	}); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(3 * time.Hour).UTC()
	planUsed(t, engine, "openai", 50, later)
	if err := engine.Quota.Record(quota.Status{Provider: "anthropic", Auth: "oauth", ObservedAt: time.Now().UTC(), Source: "query",
		Windows: []quota.Window{{Name: "seven_day", UsedPercent: 30, ResetAt: &later},
			{Name: "seven_day_fable", UsedPercent: 100, ResetAt: &later}}}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Quota.Record(quota.Status{Provider: "anthropic", Auth: "oauth", ObservedAt: time.Now().UTC().Add(time.Second),
		Source: "response", Windows: []quota.Window{{Name: "seven_day", UsedPercent: 31, ResetAt: &later}}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		slot, model, candidate, reason string
		left                           float64
	}{
		{"lead", "claude-opus-5-5", "primary", "primary", 69},
		{"consult", "gpt-6.2-astra", "fallback", "primary_stopped", 0},
	} {
		input := slotRequest(t, tc.slot)
		input.ModelSlot = tc.slot
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		final := completed(t, engine, run.ID)
		choice := final.Request.ModelChoice
		if final.Request.Model != tc.model || choice == nil || choice.Candidate != tc.candidate || choice.Reason != tc.reason ||
			choice.PrimaryLeft == nil || *choice.PrimaryLeft != tc.left {
			t.Fatalf("slot %s ran on %s with %+v", tc.slot, final.Request.Model, choice)
		}
	}
	if got := strings.Join(models(), ","); got != "claude-opus-5-5,gpt-6.2-astra" {
		t.Fatalf("the models saw %s", got)
	}
}

func TestAModelSlotStopsWhenEveryRouteIsAtItsStopLine(t *testing.T) {
	engine, models := slotEngine(t)
	soon, later := time.Now().Add(time.Hour).UTC().Truncate(time.Second), time.Now().Add(5*time.Hour).UTC()
	planUsed(t, engine, "openai", 98, later)
	planUsed(t, engine, "anthropic", 99, soon)
	_, err := engine.Submit(t.Context(), slotRequest(t, "stopped"))
	if !errors.Is(err, core.ErrPlanLimitStop) || !strings.Contains(err.Error(), soon.Format(time.RFC3339)) || len(models()) != 0 {
		t.Fatalf("both routes at the stop line gave %v and the model saw %v", err, models())
	}
	var stop *core.PlanLimitStopError
	if !errors.As(err, &stop) {
		t.Fatalf("the stop does not carry its routes: %v", err)
	}
	wait := stop.Wait()
	if wait.Slot != "build" || wait.StopAt != 3 || wait.ResetAt == nil || !wait.ResetAt.Equal(soon) || len(wait.Routes) != 2 ||
		wait.Routes[0].Role != "primary" || wait.Routes[0].Model != "gpt-6.1-sol" ||
		wait.Routes[0].LeftPercent == nil || *wait.Routes[0].LeftPercent != 2 ||
		wait.Routes[1].Role != "fallback" || wait.Routes[1].Provider != "anthropic" ||
		wait.Routes[1].LeftPercent == nil || *wait.Routes[1].LeftPercent != 1 ||
		wait.Routes[1].ResetAt == nil || !wait.Routes[1].ResetAt.Equal(soon) {
		t.Fatalf("the stop named %+v", wait)
	}
	named := slotRequest(t, "named")
	named.Provider = provider.OpenAI
	if _, err := core.ParseRequest(named); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a slot request that also named a provider was accepted: %v", err)
	}
	unknown := slotRequest(t, "unknown")
	unknown.ModelSlot = "plan"
	if _, err := engine.Submit(t.Context(), unknown); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an unset slot was accepted: %v", err)
	}
}

func TestAQueuedSlotFollowUpGetsItsRouteWhenItStarts(t *testing.T) {
	engine, models := slotEngine(t)
	input := slotRequest(t, "head")
	head, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, head.ID)
	later := time.Now().Add(3 * time.Hour).UTC()
	planUsed(t, engine, "openai", 85, later)
	planUsed(t, engine, "anthropic", 40, later)
	key := core.QueueKey{Workspace: input.Workspace, SessionID: head.SessionID}
	follow := input
	follow.RequestID, follow.SessionID, follow.Prompt = "F", head.SessionID, "next"
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-F", Action: "add", Request: &follow})
	view := waitQueue(t, engine, key, func(v core.QueueView) bool {
		for _, item := range v.Items {
			if item.ID == "F" && item.RunID != "" {
				return true
			}
		}
		return false
	})
	var run core.RunID
	for _, item := range view.Items {
		if item.ID == "F" {
			run = item.RunID
		}
	}
	if final := completed(t, engine, run); final.State != core.Completed || final.Request.Model != "claude-sonnet-5-5" ||
		strings.Join(models(), ",") != "gpt-6.1-sol,claude-sonnet-5-5" {
		t.Fatalf("the follow-up ran %s on %s; the model saw %v", final.State, final.Request.Model, models())
	}
}

func TestARetriedSlotRequestKeepsItsFirstRouteAndASessionMayChangeRoute(t *testing.T) {
	engine, _ := slotEngine(t)
	input := slotRequest(t, "again")
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	later := time.Now().Add(3 * time.Hour).UTC()
	planUsed(t, engine, "openai", 85, later)
	planUsed(t, engine, "anthropic", 40, later)
	again, err := engine.Submit(t.Context(), input)
	if err != nil || again.ID != first.ID || again.Request.Model != "gpt-6.1-sol" {
		t.Fatalf("a retry became %s on %s: %v", again.ID, again.Request.Model, err)
	}
	next := input
	next.RequestID, next.SessionID = "next", first.SessionID
	continued, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, continued.ID); final.State != core.Completed || final.SessionIndex != 2 ||
		final.Request.Model != "claude-sonnet-5-5" || final.Request.ModelChoice.Reason != "primary_low" {
		t.Fatalf("the session went on as %s #%d on %s (%s)", final.State, final.SessionIndex, final.Request.Model, final.Error)
	}
}

func leadSlotEngine(t *testing.T, lead func(provider.Input) provider.Turn) *core.Engine {
	t.Helper()
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) { return lead(in), nil }}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Control: goalFixtureAuthority(t), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{
		{Name: "executor", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture-exec"},
			Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "fixture-fallback"}, SwitchAt: 20, StopAt: 3},
		{Name: "reviewer", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture-review"}, SwitchAt: 20, StopAt: 3},
	}); err != nil {
		t.Fatal(err)
	}
	return engine
}

func childTask(id, extra string) string {
	return `{"request_id":"` + id + `","prompt":"child",` + extra + `"mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":0,"timeout_seconds":60}`
}

func leadCall(id, name, arguments string) provider.Turn {
	return provider.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: json.RawMessage(arguments)}}}
}

func leadRequest(t *testing.T, slots map[string]int) core.Request {
	t.Helper()
	input := request(t)
	input.Prompt, input.Timeout, input.MaxTurns, input.MaxTasks, input.TaskTurns = "lead", 600, 10, 4, 4
	input.TaskModelSlots = slots
	return input
}

func slotChildren(engine *core.Engine, parent core.RunID) []core.Run {
	var children []core.Run
	for _, run := range engine.List() {
		if run.ParentRunID == parent {
			children = append(children, run)
		}
	}
	return children
}

func TestAnOrdinaryRunHandsTasksOnlyToTheSlotsItLists(t *testing.T) {
	var mu sync.Mutex
	var schema string
	engine := leadSlotEngine(t, func(in provider.Input) provider.Turn {
		if in.Messages[0].Content == "child" {
			return provider.Turn{Text: "Child result"}
		}
		results := toolResults(in.Messages)
		var first core.Run
		_ = json.Unmarshal([]byte(results["first"]), &first)
		switch len(results) {
		case 0:
			mu.Lock()
			for _, tool := range in.Tools {
				if tool.Name == "task_spawn" {
					schema = string(tool.Parameters)
				}
			}
			mu.Unlock()
			return leadCall("first", "task_spawn", childTask("first", `"model_slot":"executor",`))
		case 1:
			return leadCall("stranger", "task_spawn", childTask("stranger", `"model_slot":"reviewer",`))
		case 2:
			return leadCall("wait", "task_wait", `{"id":"`+string(first.ID)+`"}`)
		case 3:
			return leadCall("again", "task_spawn", childTask("again", `"continue_run_id":"`+string(first.ID)+`",`))
		case 4:
			return leadCall("third", "task_spawn", childTask("third", `"model_slot":"executor",`))
		}
		return provider.Turn{Text: "Root result"}
	})
	for name, slots := range map[string]map[string]int{"invalid name": {"Bad Name": 1}, "cap over 16": {"executor": 17}, "negative cap": {"executor": -1}} {
		if _, err := core.ParseRequest(leadRequest(t, slots)); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%s in task_model_slots was accepted: %v", name, err)
		}
	}
	lineage := leadRequest(t, nil)
	lineage.Goal = &core.GoalReference{ID: "goal", OperationID: "operation"}
	if _, err := core.ParseRequest(lineage); err != nil {
		t.Fatalf("a goal's run request did not parse: %v", err)
	}
	lineage.TaskModelSlots = map[string]int{"executor": 1}
	if _, err := core.ParseRequest(lineage); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a goal's run carried task_model_slots: %v", err)
	}
	if _, err := engine.Submit(t.Context(), leadRequest(t, map[string]int{"nope": 1})); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a slot the roster does not set was accepted: %v", err)
	}
	goal := goalSpec(t, engine, request(t))
	goal.Template.TaskModelSlots = map[string]int{"executor": 1}
	if _, err := engine.CreateGoal(t.Context(), goal); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a goal template carried task_model_slots: %v", err)
	}
	run, err := engine.Submit(t.Context(), leadRequest(t, map[string]int{"executor": 2}))
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the lead did not finish: %+v", final)
	}
	mu.Lock()
	offered := schema
	mu.Unlock()
	if !strings.Contains(offered, `"model_slot":{"type":"string","enum":["executor"]`) {
		t.Fatalf("task_spawn did not offer exactly the listed slots: %s", offered)
	}
	children := slotChildren(engine, run.ID)
	if len(children) != 2 {
		t.Fatalf("children past consent or cap were admitted: %+v", children)
	}
	for _, child := range children {
		if child.Request.ModelSlot != "executor" || child.Request.Provider != provider.OpenAI || child.Request.Model != "fixture-exec" ||
			child.Request.AuthBindingID != "" || child.Request.ModelChoice == nil || child.Request.TaskModelSlots != nil {
			t.Fatalf("a child left the slot's route or inherited the consent: %+v", child.Request)
		}
	}
	if children[0].SessionID != children[1].SessionID {
		t.Fatal("the continuation left its child's session")
	}
	toolResultHolds(t, engine, run.ID, "stranger", `"refused":"slot_not_allowed"`, `"allowed":["executor"]`, `"tool_error"`)
	toolResultHolds(t, engine, run.ID, "third", `"refused":"slot_task_limit"`, `"limit":2`, `"tool_error"`)
}

func TestAnOrdinaryRunsSlotChildFollowsPlanLimits(t *testing.T) {
	later := time.Now().Add(3 * time.Hour).UTC()
	for _, tc := range []struct {
		name              string
		openai, anthropic float64
	}{{"fallback", 85, 40}, {"stopped", 98, 99}} {
		t.Run(tc.name, func(t *testing.T) {
			engine := leadSlotEngine(t, func(in provider.Input) provider.Turn {
				if in.Messages[0].Content == "child" {
					return provider.Turn{Text: "Child result"}
				}
				if len(toolResults(in.Messages)) == 0 {
					return leadCall("child", "task_spawn", childTask("child", `"model_slot":"executor",`))
				}
				return provider.Turn{Text: "The lead did the work itself"}
			})
			planUsed(t, engine, "openai", tc.openai, later)
			planUsed(t, engine, "anthropic", tc.anthropic, later)
			run, err := engine.Submit(t.Context(), leadRequest(t, map[string]int{"executor": 0}))
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("the lead did not finish: %+v", final)
			}
			children := slotChildren(engine, run.ID)
			if tc.name == "fallback" {
				if len(children) != 1 || children[0].Request.Provider != provider.Anthropic || children[0].Request.Model != "fixture-fallback" ||
					children[0].Request.ModelChoice == nil || children[0].Request.ModelChoice.Reason != "primary_low" {
					t.Fatalf("the child did not take the fuller fallback: %+v", children)
				}
				return
			}
			if len(children) != 0 {
				t.Fatalf("a child ran past the stop line: %+v", children)
			}
			toolResultHolds(t, engine, run.ID, "child", `"refused":"plan_limit_stop"`, `"plan_wait":{"slot":"executor","stop_at_percent":3`)
		})
	}
}

func TestATeamCannotPassAnOrdinaryRunsSlotCap(t *testing.T) {
	engine := leadSlotEngine(t, func(in provider.Input) provider.Turn {
		if in.Messages[0].Content == "child" {
			return provider.Turn{Text: "Child result"}
		}
		if len(toolResults(in.Messages)) == 0 {
			return leadCall("team", "task_team", `{"request_id":"team","tasks":[`+childTask("one", `"model_slot":"executor",`)+","+
				childTask("two", `"model_slot":"executor",`)+"]}")
		}
		return provider.Turn{Text: "Root result"}
	})
	run, err := engine.Submit(t.Context(), leadRequest(t, map[string]int{"executor": 1}))
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || len(slotChildren(engine, run.ID)) != 0 {
		t.Fatalf("a team passed the slot cap: %+v", final)
	}
	toolResultHolds(t, engine, run.ID, "team", `"refused":"slot_task_limit"`)
}

func TestAnOrdinaryRunsSlotChildTakesTheSlotsOwnAccount(t *testing.T) {
	lead := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			return provider.Turn{Text: "Child result"}, nil
		}
		if len(toolResults(in.Messages)) == 0 {
			return leadCall("child", "task_spawn", childTask("child", `"model_slot":"executor",`)), nil
		}
		return provider.Turn{Text: "Root result"}, nil
	}}
	engine, _, _ := boundEngine(t, lead)
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "executor",
		Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture-exec"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), leadRequest(t, map[string]int{"executor": 1}))
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	children := slotChildren(engine, run.ID)
	if final.State != core.Completed || final.Request.AuthBindingID == "" || len(children) != 1 {
		t.Fatalf("the lead or its slot child did not run: %+v %d children", final, len(children))
	}
	if child := children[0].Request; child.Auth != provider.OAuth || child.AuthBindingID == "" || child.AuthBindingID == final.Request.AuthBindingID {
		t.Fatalf("the slot child kept the parent's account binding: parent %s, child %s on %s", final.Request.AuthBindingID, child.AuthBindingID, child.Auth)
	}
}

func toolResultHolds(t *testing.T, engine *core.Engine, run core.RunID, id string, parts ...string) {
	t.Helper()
	for _, event := range runEvents(t, engine, run) {
		if message := event.Message; message != nil && message.Role == provider.ToolRole && message.ToolCallID == id {
			for _, part := range parts {
				if !strings.Contains(message.Content, part) {
					t.Fatalf("the %s result lacks %s: %s", id, part, message.Content)
				}
			}
			return
		}
	}
	t.Fatalf("no tool result for %s", id)
}

func TestAChildKeepsItsRunsSlotWithoutConsentAndAnotherSlotNeedsIt(t *testing.T) {
	engine := leadSlotEngine(t, func(in provider.Input) provider.Turn {
		if in.Messages[0].Content == "child" {
			return provider.Turn{Text: "Child result"}
		}
		results, owner := toolResults(in.Messages), ""
		for _, message := range in.Messages {
			if message.Role == provider.User {
				owner = message.Content
			}
		}
		id := func(call string) string {
			var run core.Run
			_ = json.Unmarshal([]byte(results[call]), &run)
			return string(run.ID)
		}
		steps := []provider.Turn{
			leadCall("plain", "task_spawn", childTask("plain", "")),
			leadCall("wait-plain", "task_wait", `{"id":"`+id("plain")+`"}`),
			leadCall("keep", "task_spawn", childTask("keep", `"continue_run_id":"`+id("plain")+`",`)),
			leadCall("first", "task_spawn", childTask("first", `"model_slot":"executor",`)),
			leadCall("named", "task_spawn", childTask("named", `"model_slot":"reviewer",`)),
			leadCall("wait-first", "task_wait", `{"id":"`+id("first")+`"}`),
		}
		if owner == "next" {
			steps = []provider.Turn{leadCall("again", "task_spawn", childTask("again", `"continue_run_id":"`+id("first")+`",`))}
		}
		for _, step := range steps {
			if _, done := results[step.ToolCalls[0].ID]; !done {
				return step
			}
		}
		return provider.Turn{Text: "Root result"}
	})
	first := leadRequest(t, map[string]int{"executor": 0})
	first.RequestID, first.ModelSlot, first.Provider, first.Auth, first.Model = "first-run", "reviewer", "", "", ""
	run, err := engine.Submit(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || final.Request.Model != "fixture-review" {
		t.Fatalf("the lead did not finish on its slot: %+v", final)
	}
	children := map[string]core.Run{}
	for _, child := range slotChildren(engine, run.ID) {
		children[child.TaskRequest.RequestID] = child
	}
	if len(children) != 3 {
		t.Fatalf("the plain, continued and executor children were not all admitted: %d children", len(children))
	}
	for _, name := range []string{"plain", "keep"} {
		if child := children[name].Request; child.ModelSlot != "reviewer" || child.Model != "fixture-review" || child.ModelChoice == nil {
			t.Fatalf("the %s child left its run's slot route: %+v", name, child)
		}
	}
	if children["keep"].SessionID != children["plain"].SessionID || children["first"].Request.Model != "fixture-exec" {
		t.Fatalf("the continuation or the executor child ran elsewhere: %+v", children)
	}
	toolResultHolds(t, engine, run.ID, "named", `"refused":"slot_not_allowed"`, `"slot":"reviewer"`, `"allowed":["executor"]`)
	next := leadRequest(t, nil)
	next.RequestID, next.Prompt, next.SessionID, next.Workspace = "next-run", "next", run.SessionID, first.Workspace
	next.ModelSlot, next.Provider, next.Auth, next.Model = "reviewer", "", "", ""
	again, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, again.ID); final.State != core.Completed || len(slotChildren(engine, again.ID)) != 0 {
		t.Fatalf("the next run continued its executor child without consent: %+v", final)
	}
	toolResultHolds(t, engine, again.ID, "again", `"refused":"slot_not_allowed"`, `"slot":"executor"`)
}
