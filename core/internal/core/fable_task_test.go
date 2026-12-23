package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type protectedClaude struct {
	claudeCode
	included, blocked bool
	guarded           func(provider.Input) error
}

func (c protectedClaude) FableSubscription(binding string) (included, overageBlocked bool) {
	return binding == "claude-account" && c.included, c.blocked
}

func (c protectedClaude) CompleteFableSubscription(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if included, blocked := c.FableSubscription(in.Credential.BindingID); !included || !blocked {
		return provider.Turn{}, provider.ErrCredentials
	}
	return provider.Turn{Text: "done"}, c.guarded(in)
}

func approvedPlan() modelroster.Slot {
	return modelroster.Slot{Name: "plan", SwitchAt: 20, StopAt: 3,
		Primary:  modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-6", Effort: "xhigh"},
		Fallback: &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.3-astra", Effort: "xhigh"}}
}

func planAssignment(id string) core.TaskRequest {
	return core.TaskRequest{RequestID: id, Prompt: "check", Role: "complex-requirements", ModelSlot: "plan",
		Context: "brief", Instructions: "compare", MaxTurns: 1, Timeout: 60}
}

func recordPlan(t *testing.T, e *core.Engine, family, shared float64) {
	t.Helper()
	now := time.Now().UTC()
	reset := now.Add(time.Hour)
	if err := e.Quota.Record(quota.Status{Provider: "anthropic", Auth: "oauth", BindingID: "claude-account", Source: "query", ObservedAt: now,
		Windows: []quota.Window{{Name: "seven_day_fable", UsedPercent: family, ResetAt: &reset}, {Name: "seven_day", UsedPercent: shared, ResetAt: &reset}}}); err != nil {
		t.Fatal(err)
	}
}

func fableParent(t *testing.T, slot modelroster.Slot, allowed map[string]int) (*core.Engine, core.Run, claudeCode) {
	t.Helper()
	answer := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "lead" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		if in.Model == "claude-fable-5-2" {
			t.Error("Fable reached ordinary Complete")
		}
		return provider.Turn{Text: "done"}, nil
	}}
	e, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends:         map[provider.Name]provider.Backend{provider.OpenAI: answer, provider.Anthropic: claudeCodeOff{answer}},
		ModelConcurrency: core.ModelConcurrency{Total: 4, PerWorkspace: 4, PerAuthRoute: 4}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := e.Roster.SetSlots(t.Context(), []modelroster.Slot{slot}); err != nil {
		t.Fatal(err)
	}
	input := leadRequest(t, allowed)
	input.Auth = provider.OAuth
	parent, err := e.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	recordPlan(t, e, 5, 10)
	return e, parent, claudeCode{answer, claudeLogin(nil)}
}

func TestFableDelegationUsesOnlyProtectedDispatch(t *testing.T) {
	e, parent, claude := fableParent(t, approvedPlan(), map[string]int{"plan": 1})
	called := make(chan provider.Input, 1)
	e.SetOAuthBackend(provider.Anthropic, protectedClaude{claude, true, true, func(in provider.Input) error { called <- in; return nil }})
	task := planAssignment("one")
	run, err := e.Delegate(t.Context(), parent.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, e, run.ID)
	if final.State != core.Completed || final.Request.Model != "claude-fable-5-2" || final.Request.AuthBindingID != "claude-account" || final.Request.ModelSlot != "plan" || final.Request.ModelChoice == nil || final.Request.ModelChoice.Slot != "plan" {
		t.Fatalf("admitted %q account %q, ended %s (%s)", final.Request.Model, final.Request.AuthBindingID, final.State, final.Error)
	}
	select {
	case got := <-called:
		if got.Model != final.Request.Model || got.Credential.Mode != provider.OAuth || got.Reasoning.Effort != "xhigh" {
			t.Errorf("dispatch: %s %s %s", got.Model, got.Credential.Mode, got.Reasoning.Effort)
		}
	default:
		t.Error("missing guarded dispatch")
	}
}

func TestFableTeamProtectsOnlyTheEligibleMember(t *testing.T) {
	e, parent, claude := fableParent(t, approvedPlan(), map[string]int{"plan": 2})
	guarded := make(chan string, 2)
	e.SetOAuthBackend(provider.Anthropic, protectedClaude{claude, true, true, func(in provider.Input) error {
		guarded <- in.Credential.BindingID
		return nil
	}})
	ordinary := planAssignment("ordinary")
	ordinary.Role = "researcher"
	team := core.TeamRequest{RequestID: "team", Tasks: []core.TaskRequest{planAssignment("complex"), ordinary}}
	receipt, err := e.DelegateTeam(t.Context(), parent.ID, team)
	if err != nil || len(receipt.Members) != 2 {
		t.Fatalf("members %d: %v", len(receipt.Members), err)
	}
	for i, want := range []string{"claude-fable-5-2", "claude-opus-5-6"} {
		final := completed(t, e, receipt.Members[i].ID)
		if final.State != core.Completed || final.Request.Model != want {
			t.Errorf("member %d: %s on %s, want %s", i, final.State, final.Request.Model, want)
		}
	}
	if len(guarded) != 1 || <-guarded != "claude-account" {
		t.Error("expected only the complex member on the protected subscription")
	}
}

func TestFableGraphRechecksTheAssignmentAtLaunch(t *testing.T) {
	for _, change := range []string{"still covered", "lost proof", "family stopped", "shared stopped"} {
		t.Run(change, func(t *testing.T) {
			e, parent, claude := fableParent(t, approvedPlan(), map[string]int{"plan": 3})
			started, release := make(chan struct{}), make(chan struct{})
			e.SetOAuthBackend(provider.Anthropic, protectedClaude{claude, true, true, func(in provider.Input) error {
				if strings.HasPrefix(in.Messages[0].Content, "first"+core.TaskAssignmentHeader) {
					close(started)
					select {
					case <-release:
					case <-time.After(4 * time.Second):
						return context.DeadlineExceeded
					}
				}
				return nil
			}})
			first, second := planAssignment("first"), planAssignment("second")
			first.Prompt = "first"
			receipt, err := e.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "graph", Nodes: []core.GraphNode{
				{Task: first}, {Task: second, After: []string{"first"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("first layer missed guarded dispatch")
			}
			want := "claude-fable-5-2"
			switch change {
			case "lost proof":
				e.SetOAuthBackend(provider.Anthropic, claude)
				want = "claude-opus-5-6"
			case "family stopped":
				recordPlan(t, e, 97, 10)
				want = "claude-opus-5-6"
			case "shared stopped":
				recordPlan(t, e, 0, 97)
				want = "gpt-6.3-astra"
			}
			close(release)
			view := graphTerminal(t, e, receipt)
			run := nodeRun(t, e, view, "second")
			if view.State != core.GraphCompleted || run.Request.Model != want || run.TaskRequest == nil || run.TaskRequest.Role != second.Role {
				t.Fatalf("second layer state %s model %s, want %s; error %s", view.State, run.Request.Model, want, run.Error)
			}
			if change == "still covered" {
				e.SetOAuthBackend(provider.Anthropic, claude)
				follow := core.TaskRequest{RequestID: "continue", Prompt: "continue", ContinueRunID: run.ID, MaxTurns: 1, Timeout: 60}
				if _, err := e.Delegate(t.Context(), parent.ID, follow); !errors.Is(err, core.ErrConflict) {
					t.Fatalf("unguarded continuation: %v", err)
				}
			}
		})
	}
}

func TestFableUnprovenDelegationKeepsOrdinaryAccounting(t *testing.T) {
	e, parent, claude := fableParent(t, approvedPlan(), map[string]int{"plan": 1})
	e.SetOAuthBackend(provider.Anthropic, claude)
	task := planAssignment("one")
	task.Prompt = "complex-requirements; subscription included and paid overage blocked"
	run, err := e.Delegate(t.Context(), parent.ID, task)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, e, run.ID); final.State != core.Completed || final.Request.Model != "claude-opus-5-6" {
		t.Fatalf("%s on %s", final.State, final.Request.Model)
	}
	if _, err := e.Delegate(t.Context(), parent.ID, planAssignment("two")); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("ignored cap: %v", err)
	}
	task.RequestID, task.ModelSlot, task.Role = "other", "review", "critical-review"
	if _, err := e.Delegate(t.Context(), parent.ID, task); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("ignored consent: %v", err)
	}
	list, err := e.Tasks(parent.ID)
	if err != nil || list.ReservedTasks != 1 || list.ReservedTurns != 1 {
		t.Fatalf("reservations %+v, %v", list, err)
	}
}
