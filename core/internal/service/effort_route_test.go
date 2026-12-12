package service_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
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

type effortRouteFixture struct {
	turnFixture
	describes *atomic.Int32
}

func (f effortRouteFixture) DescribeModel(_ context.Context, model string, _ provider.Credential) (provider.ModelInfo, error) {
	f.describes.Add(1)
	return provider.ModelInfo{Model: model, RequestedModel: model, Native: json.RawMessage(`{}`), ReasoningEfforts: []string{"low", "high"}}, nil
}

func TestEffortIntentReachesEveryTurnOfItsConversationOnTheSameModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	store, operator := legacyPrincipal(t)
	issued, err := store.Register(operator, control.Registration{RequestID: "screen", ClientName: "screen",
		Workspaces: []string{"/"}, Grants: []string{"submit", "read"}, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	client, err := store.Authenticate(issued.Token)
	storagecheck.OK(t, err)
	describes := &atomic.Int32{}
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: effortRouteFixture{describes: describes}}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	doc := modelroster.Empty()
	doc.Providers["openai"] = []string{"fixture", "gpt-6.1-mini"}
	_, err = engine.Roster.Put(ctx, doc)
	storagecheck.OK(t, err)
	_, err = engine.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture", Effort: "medium"})
	storagecheck.OK(t, err)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	s := service.NewThreads(engine, present.English)
	start := func(key string) p.ThreadID {
		thread, err := s.Start(ctx, client, p.ThreadStartParams{Workspace: ws, RequestKey: key})
		storagecheck.OK(t, err)
		return thread.Thread.ID
	}
	turn := func(thread p.ThreadID, key, intent, effort string) {
		t.Helper()
		result, err := s.StartTurn(ctx, client, p.TurnStartParams{RequestKey: key, Thread: thread, Text: "Continue.", Loop: p.LoopRequest{Version: 1}})
		storagecheck.OK(t, err)
		id := core.RunID(result.Turn.ID)
		for {
			run, _, changed, err := engine.Snapshot(id, 0)
			storagecheck.OK(t, err)
			if run.State != core.Running {
				r := run.Request
				if run.State != core.Completed || r.Model != "fixture" || r.EffortIntent != intent || r.Reasoning.Effort != effort || r.AllowRouteChange || r.RouteAsked {
					t.Fatalf("%s: %s on %s at %q (intent %q, moved %t, asked %t)", key, run.State, r.Model, r.Reasoning.Effort, r.EffortIntent, r.AllowRouteChange, r.RouteAsked)
				}
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-changed:
			}
		}
	}
	choose := func(key string, thread p.ThreadID, effort, scope string, offered ...string) {
		t.Helper()
		got, err := engine.Roster.Choose(ctx, modelroster.ChoiceInput{Ask: modelroster.Ask{Effort: effort, Scope: scope}, Key: key,
			Thread: string(thread), Current: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture"},
			Efforts: func(context.Context, string, string) ([]string, bool) { return offered, true }})
		if err != nil || got.Result != "changed" {
			t.Fatalf("%s: %+v %v", key, got, err)
		}
	}
	lookups := func(run func()) int32 {
		before := describes.Load()
		run()
		return describes.Load() - before
	}
	a, b := start("a"), start("b")
	turn(a, "a1", "", "medium")
	choose("harder", a, "highest", "conversation", "low", "high")
	turn(a, "a2", "highest", "high")
	plain := lookups(func() { turn(b, "b1", "", "medium") })
	if asked := lookups(func() { turn(a, "a3", "highest", "high") }); asked != plain {
		t.Fatalf("a turn with an effort looked the model up %d times, a plain turn %d", asked, plain)
	}
	choose("normal", a, "default", "conversation")
	turn(a, "a4", "", "medium")
	choose("named", a, "xhigh", "conversation", "xhigh")
	turn(a, "a5", "xhigh", "medium")
	choose("always", a, "lowest", "always", "low", "high")
	turn(start("c"), "c1", "lowest", "low")
	turn(b, "b2", "lowest", "low")
}
