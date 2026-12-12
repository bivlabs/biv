package service_test

import (
	"context"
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
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestChosenModelReachesOnlyItsConversationsNextTurns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	store, operator := legacyPrincipal(t)
	issued, err := store.Register(operator, control.Registration{RequestID: "screen", ClientName: "screen",
		Workspaces: []string{"/"}, Grants: []string{"submit", "read"}, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	client, err := store.Authenticate(issued.Token)
	storagecheck.OK(t, err)
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: turnFixture{}}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	doc := modelroster.Empty()
	doc.Providers["openai"] = []string{"fixture", "gpt-6.1-mini", "gpt-6.1-sol"}
	_, err = engine.Roster.Put(ctx, doc)
	storagecheck.OK(t, err)
	fixture := modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture"}
	_, err = engine.Roster.SetDefault(ctx, new(modelroster.Default(fixture)))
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
	route := func(key string, r core.Request, model string, moved bool) {
		t.Helper()
		if r.Provider != provider.OpenAI || r.Auth != provider.OAuth || r.Model != model || r.AllowRouteChange != moved || r.RouteAsked != moved {
			t.Fatalf("%s: %s/%s/%s moved=%t asked=%t", key, r.Provider, r.Auth, r.Model, r.AllowRouteChange, r.RouteAsked)
		}
	}
	a, b := start("a"), start("b")
	route("a1", turn(a, "a1"), "fixture", false)
	route("b1", turn(b, "b1"), "fixture", false)
	choose := func(key string, thread p.ThreadID, current, model, scope string) {
		t.Helper()
		got, err := engine.Roster.Choose(ctx, modelroster.ChoiceInput{Ask: modelroster.Ask{Model: model, Scope: scope}, Key: key,
			Thread: string(thread), Current: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: current}})
		if err != nil || got.Result != "changed" {
			t.Fatalf("%s: %+v %v", key, got, err)
		}
	}
	choose("k1", a, "fixture", "gpt-6.1-mini", "conversation")
	route("a2", turn(a, "a2"), "gpt-6.1-mini", true)
	route("b2", turn(b, "b2"), "fixture", false)
	route("a3", turn(a, "a3"), "gpt-6.1-mini", false)
	choose("k2", a, "gpt-6.1-mini", "gpt-6.1-sol", "always")
	route("c1", turn(start("c"), "c1"), "gpt-6.1-sol", false)
	route("b3", turn(b, "b3"), "fixture", false)
	route("a4", turn(a, "a4"), "gpt-6.1-sol", true)
}
