package core_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

type signIns struct {
	mu      sync.Mutex
	reasons map[provider.Name]string
}

func (s *signIns) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func (s *signIns) Availability(name provider.Name, _ provider.AuthMode) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reasons[name]
}

func (s *signIns) set(name provider.Name, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reasons == nil {
		s.reasons = map[provider.Name]string{}
	}
	s.reasons[name] = reason
}

type claudeCode struct {
	backend
	login func(context.Context) (string, error)
}

func (c claudeCode) Login(ctx context.Context) (string, error) { return c.login(ctx) }
func (claudeCode) SignInCommand() string                       { return "claude auth login" }

type claudeCodeOff struct{ backend }

func (claudeCodeOff) OAuthOff() error { return provider.ErrClaudeCodeRouteOff }

func claudeLogin(err error) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		if err != nil {
			return "", err
		}
		return "claude-account", nil
	}
}

var claudeMissing = fmt.Errorf("%w: %w", provider.ErrCredentials, provider.ErrClaudeCodeNotInstalled)

func signInEngine(t *testing.T, creds *signIns, clock func() time.Time, answer func(provider.Input) provider.Turn) (*core.Engine, backend, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var models []string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		mu.Lock()
		models = append(models, in.Model)
		mu.Unlock()
		if answer != nil {
			return answer(in), nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: creds, Clock: clock,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: claudeCodeOff{adapter}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{
		{Name: "frontend", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-front"},
			Fallback: &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-front"}, SwitchAt: 20, StopAt: 3},
		{Name: "claude", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-only"}, SwitchAt: 20, StopAt: 3},
	}); err != nil {
		t.Fatal(err)
	}
	return engine, adapter, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), models...)
	}
}

func slotOn(t *testing.T, id, slot string) core.Request {
	t.Helper()
	input := slotRequest(t, id)
	input.ModelSlot = slot
	return input
}

func TestASlotNeverRunsOnARouteWithoutAUsableSignIn(t *testing.T) {
	later := time.Now().Add(3 * time.Hour).UTC()
	for _, tc := range []struct {
		name          string
		slot          string
		claudeOff     bool
		claude        error
		gpt           string
		claudeUsed    float64
		gptUsed       float64
		model, reason string
		routes        string
	}{
		{"both signed in", "frontend", false, nil, "", -1, -1, "claude-front", "primary", ""},
		{"the Claude Code route off", "frontend", true, nil, "", -1, -1, "gpt-front", "primary_unavailable", ""},
		{"Claude Code not installed", "frontend", false, claudeMissing, "", -1, -1, "gpt-front", "primary_unavailable", ""},
		{"Claude Code signed out", "frontend", false, provider.ErrCredentials, "", -1, -1, "gpt-front", "primary_unavailable", ""},
		{"the fallback alone at its stop line", "frontend", true, nil, "", -1, 98, "", "plan_limit_stop", "fallback"},
		{"a fallback without a sign-in is never switched to", "frontend", false, nil, access.NotSignedIn, 98, 40, "", "plan_limit_stop", "primary"},
		{"a low primary keeps away from a fallback to sign in again", "frontend", false, nil, access.ReauthRequired, 85, 40, "claude-front", "primary", ""},
		{"no route with a usable sign-in", "frontend", true, nil, access.NotSignedIn, -1, -1, "", "slot_unavailable",
			"primary:claude_code_route_off,fallback:not_signed_in"},
		{"a missing Claude Code and a sign-in to recover", "frontend", false, claudeMissing, access.RecoveryRequired, -1, -1, "", "slot_unavailable",
			"primary:claude_code_not_installed,fallback:recovery_required"},
		{"a single route signed out", "claude", false, provider.ErrCredentials, "", -1, -1, "", "slot_unavailable", "primary:claude_code_signed_out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			creds := &signIns{}
			creds.set(provider.OpenAI, tc.gpt)
			engine, adapter, models := signInEngine(t, creds, nil, nil)
			if !tc.claudeOff {
				engine.SetOAuthBackend(provider.Anthropic, claudeCode{adapter, claudeLogin(tc.claude)})
			}
			for name, used := range map[string]float64{"anthropic": tc.claudeUsed, "openai": tc.gptUsed} {
				if used >= 0 {
					planUsed(t, engine, name, used, later)
				}
			}
			run, err := engine.Submit(t.Context(), slotOn(t, "slot", tc.slot))
			switch tc.reason {
			case "slot_unavailable":
				var refusal *core.SlotUnavailableError
				if !errors.As(err, &refusal) || !errors.Is(err, core.ErrSlotUnavailable) {
					t.Fatalf("no route with a usable sign-in gave %v", err)
				}
				var routes []string
				for _, route := range refusal.Routes {
					routes = append(routes, route.Role+":"+route.Reason)
				}
				if refusal.Slot != tc.slot || refusal.CheckedAt.IsZero() || strings.Join(routes, ",") != tc.routes || len(models()) != 0 {
					t.Fatalf("the refusal named %+v; the model saw %v", refusal.SlotUnavailable, models())
				}
			case "plan_limit_stop":
				var stop *core.PlanLimitStopError
				if !errors.As(err, &stop) {
					t.Fatalf("the plan stop gave %v", err)
				}
				var roles []string
				for _, route := range stop.Routes {
					roles = append(roles, route.Role)
				}
				if strings.Join(roles, ",") != tc.routes || len(models()) != 0 {
					t.Fatalf("the stop named %v; the model saw %v", roles, models())
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				final := completed(t, engine, run.ID)
				if choice := final.Request.ModelChoice; final.State != core.Completed || final.Request.Model != tc.model ||
					choice == nil || choice.Reason != tc.reason || strings.Join(models(), ",") != tc.model {
					t.Fatalf("ran %s on %s with %+v; the model saw %v", final.State, final.Request.Model, choice, models())
				}
			}
		})
	}
}

func TestASlotRouteSignInIsCheckedOutsideTheEngineLockAndKeptBriefly(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Now().Add(time.Hour).UnixNano())
	advance := func(d time.Duration) { clock.Add(int64(d)) }
	creds := &signIns{}
	creds.set(provider.OpenAI, access.NotSignedIn)
	engine, adapter, _ := signInEngine(t, creds, func() time.Time { return time.Unix(0, clock.Load()) }, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var asked atomic.Bool
	engine.SetOAuthBackend(provider.Anthropic, claudeCode{adapter, func(ctx context.Context) (string, error) {
		if asked.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "", provider.ErrCredentials
	}})
	blocked := slotOn(t, "blocked", "frontend")
	refused := make(chan error, 1)
	go func() {
		_, err := engine.Submit(t.Context(), blocked)
		refused <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the slot run never asked Claude Code for its sign-in")
	}
	listed := make(chan struct{})
	go func() {
		engine.List()
		close(listed)
	}()
	select {
	case <-listed:
	case <-time.After(5 * time.Second):
		t.Fatal("a sign-in check held the engine lock")
	}
	close(release)
	select {
	case err := <-refused:
		if !errors.Is(err, core.ErrSlotUnavailable) {
			t.Fatalf("no route with a usable sign-in gave %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the slow sign-in check never ended")
	}
	submit := func(id string) (core.Run, error) { return engine.Submit(t.Context(), slotOn(t, id, "frontend")) }
	ranOn := func(run core.Run, err error, model, reason string) bool {
		return err == nil && run.Request.Model == model && run.Request.ModelChoice != nil && run.Request.ModelChoice.Reason == reason
	}
	creds.set(provider.OpenAI, "")
	if _, err := submit("too-soon"); !errors.Is(err, core.ErrSlotUnavailable) {
		t.Fatalf("an unusable answer was checked again within 5 s: %v", err)
	}
	advance(5 * time.Second)
	if run, err := submit("after-five"); !ranOn(run, err, "gpt-front", "primary_unavailable") {
		t.Fatalf("a sign-in was missed 5 s later: %+v %v", run.Request.ModelChoice, err)
	}
	creds.set(provider.OpenAI, access.NotSignedIn)
	advance(29 * time.Second)
	if run, err := submit("kept-usable"); !ranOn(run, err, "gpt-front", "primary_unavailable") {
		t.Fatalf("a usable answer was dropped within 30 s: %v", err)
	}
	advance(time.Second)
	if _, err := submit("usable-expired"); !errors.Is(err, core.ErrSlotUnavailable) {
		t.Fatalf("a usable answer was kept past 30 s: %v", err)
	}
	explicit := request(t)
	explicit.Auth, explicit.Model = provider.OAuth, "gpt-front"
	if run, err := engine.Submit(t.Context(), explicit); err != nil || completed(t, engine, run.ID).State != core.Completed {
		t.Fatalf("a run's own route was checked: %v", err)
	}
	engine.SetOAuthBackend(provider.Anthropic, claudeCode{adapter, claudeLogin(nil)})
	if run, err := submit("claude-on"); !ranOn(run, err, "claude-front", "primary") {
		t.Fatalf("a switched Claude Code route was not checked again: %v", err)
	}
}

func TestAChildOnASlotWithoutAUsableSignInIsRefusedToItsLeadWithEachRoute(t *testing.T) {
	for _, call := range []provider.Turn{
		leadCall("spawn", "task_spawn", childTask("spawn", `"model_slot":"claude",`)),
		leadCall("team", "task_team", `{"request_id":"team","tasks":[`+childTask("member", `"model_slot":"claude",`)+`]}`),
		leadCall("graph", "task_graph", `{"request_id":"graph","nodes":[{"task":`+childTask("node", `"model_slot":"claude",`)+`}]}`),
	} {
		id := call.ToolCalls[0].ID
		t.Run(id, func(t *testing.T) {
			engine, _, _ := signInEngine(t, &signIns{}, nil, func(in provider.Input) provider.Turn {
				if in.Messages[0].Content == "child" {
					return provider.Turn{Text: "Child result"}
				}
				if _, done := toolResults(in.Messages)[id]; !done {
					return call
				}
				return provider.Turn{Text: "The lead did the work itself"}
			})
			run, err := engine.Submit(t.Context(), leadRequest(t, map[string]int{"claude": 0}))
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed || len(slotChildren(engine, run.ID)) != 0 {
				t.Fatalf("a child ran on a slot without a usable sign-in: %+v", final)
			}
			toolResultHolds(t, engine, run.ID, id, `"refused":"slot_unavailable"`, `"slot":"claude"`,
				`"routes":[{"role":"primary","provider":"anthropic","auth":"oauth","model":"claude-only","reason":"claude_code_route_off"}]`, `"tool_error"`)
		})
	}
}

func TestAQueuedSlotEntryWithoutAUsableSignInPausesItsQueue(t *testing.T) {
	creds := &signIns{}
	creds.set(provider.OpenAI, access.NotSignedIn)
	engine, _, _ := signInEngine(t, creds, nil, nil)
	first := request(t)
	run, err := engine.Submit(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	key := core.QueueKey{Workspace: first.Workspace, SessionID: run.SessionID}
	next := slotOn(t, "queued-frontend", "frontend")
	next.Workspace, next.SessionID = first.Workspace, run.SessionID
	if _, err := engine.ChangeQueue(t.Context(), core.QueueChange{QueueKey: key, RequestID: "enqueue-frontend", Action: "add",
		AfterRunID: run.ID, Request: &next}); err != nil {
		t.Fatal(err)
	}
	view := waitQueue(t, engine, key, func(v core.QueueView) bool { return v.Policy.Paused })
	if view.Policy.Reason != "run admission failed" || len(view.Items) != 1 || view.Items[0].State != "waiting" ||
		!strings.HasPrefix(view.Items[0].Error, core.ErrSlotUnavailable.Error()) || !strings.Contains(view.Items[0].Error, "claude_code_route_off") {
		t.Fatalf("the queue did not pause on the slot's missing sign-in: %+v", view)
	}
}
