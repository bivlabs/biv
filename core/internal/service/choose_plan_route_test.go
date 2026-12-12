package service_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/slotsfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestChoosePlanMovesOnlyItsConversationOnAnInstalledEngine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	store, operator := legacyPrincipal(t)
	issued, err := store.Register(operator, control.Registration{RequestID: "screen", ClientName: "screen",
		Workspaces: []string{"/"}, Grants: []string{"submit", "read"}, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	client, err := store.Authenticate(issued.Token)
	storagecheck.OK(t, err)
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: turnFixture{}, provider.Anthropic: turnFixture{}}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	var slots []modelroster.Slot
	storagecheck.OK(t, json.Unmarshal([]byte(slotsfixture.Recommended), &slots))
	_, err = engine.Roster.SetSlots(ctx, slots)
	storagecheck.OK(t, err)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	s := service.NewThreads(engine, present.English)
	start := func(key string) p.ThreadID {
		thread, err := s.Start(ctx, client, p.ThreadStartParams{Workspace: ws, RequestKey: key})
		storagecheck.OK(t, err)
		return thread.Thread.ID
	}
	turn := func(thread p.ThreadID, key string) core.Request {
		t.Helper()
		result, err := s.StartTurn(ctx, client, p.TurnStartParams{RequestKey: key, Thread: thread, Text: "Continue."})
		storagecheck.OK(t, err)
		id := core.RunID(result.Turn.ID)
		for {
			run, _, changed, err := engine.Snapshot(id, 0)
			storagecheck.OK(t, err)
			if run.State != core.Running {
				if run.State != core.Completed {
					t.Fatalf("turn %s: %s: %s", key, run.State, run.Error)
				}
				return run.Request
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-changed:
			}
		}
	}
	route := func(key string, r core.Request, name provider.Name, model string, asked bool) {
		t.Helper()
		if r.Provider != name || r.Auth != provider.OAuth || r.Model != model || r.Reasoning.Effort != "xhigh" || r.RouteAsked != asked {
			t.Fatalf("%s: %s/%s/%s effort=%s asked=%t", key, r.Provider, r.Auth, r.Model, r.Reasoning.Effort, r.RouteAsked)
		}
	}
	choose := func(key string, thread p.ThreadID, last core.Request, ask modelroster.Ask) {
		t.Helper()
		ask.Scope = "conversation"
		got, err := engine.Roster.Choose(ctx, modelroster.ChoiceInput{Ask: ask, Key: key, Thread: string(thread), ClaudeOn: true,
			Current: modelroster.Choice{Provider: string(last.Provider), Auth: string(last.Auth), Model: last.Model, Effort: last.Reasoning.Effort}})
		if err != nil || got.Result != "changed" {
			t.Fatalf("%s: %+v %v", key, got, err)
		}
	}
	a, b := start("a"), start("b")
	a1 := turn(a, "a1")
	route("a1", a1, provider.OpenAI, "gpt-6.2-sol", false)
	choose("claude", a, a1, modelroster.Ask{Plan: modelroster.PlanClaude})
	a2 := turn(a, "a2")
	route("a2", a2, provider.Anthropic, "claude-sonnet-5-5", true)
	route("b1", turn(b, "b1"), provider.OpenAI, "gpt-6.2-sol", false)
	route("a3", turn(a, "a3"), provider.Anthropic, "claude-sonnet-5-5", false)
	choose("default", a, a2, modelroster.Ask{Profile: "default"})
	a4 := turn(a, "a4")
	route("a4", a4, provider.OpenAI, "gpt-6.2-sol", false)
	if a4.ModelSlot != "work" {
		t.Fatalf("back to the default did not return to the work slot: %q", a4.ModelSlot)
	}
}
