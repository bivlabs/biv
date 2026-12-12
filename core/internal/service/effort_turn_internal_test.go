package service

import (
	"context"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type effortCredentials struct{ provider.Backend }

func (effortCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func TestEffortIntentReachesUnattendedAndReminderTurnsButNotLegacyOnes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: effortCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: effortCredentials{}}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	doc := modelroster.Empty()
	doc.Providers["openai"] = []string{"fixture"}
	_, err = engine.Roster.Put(ctx, doc)
	storagecheck.OK(t, err)
	_, err = engine.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture", Effort: "medium"})
	storagecheck.OK(t, err)
	_, err = engine.Roster.Choose(ctx, modelroster.ChoiceInput{Ask: modelroster.Ask{Effort: "highest", Scope: "always"}, Key: "always",
		Thread: "thread", Current: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture"},
		Efforts: func(context.Context, string, string) ([]string, bool) { return []string{"high"}, true }})
	storagecheck.OK(t, err)
	s := NewThreads(engine, present.English)
	for _, tc := range []struct {
		name       string
		unattended bool
		turnLoop   int
		passedLoop int
		intent     string
	}{
		{"an unattended loop turn", true, 1, 1, "highest"},
		{"a reminder turn", true, 1, 0, "highest"},
		{"an attended loop turn", false, 1, 1, "highest"},
		{"a legacy turn", false, 0, 0, ""},
	} {
		req := core.Request{SessionID: "thread", Unattended: tc.unattended, Loop: core.LoopRequest{Version: tc.turnLoop}}
		if err := selectTurnRoute(ctx, s, &req, p.ThreadID(req.SessionID), nil, p.LoopRequest{Version: tc.passedLoop}); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if req.Model != "fixture" || req.EffortIntent != tc.intent || req.Reasoning.Effort != "medium" {
			t.Fatalf("%s: %s at %q with intent %q", tc.name, req.Model, req.Reasoning.Effort, req.EffortIntent)
		}
	}
}
