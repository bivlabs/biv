package core_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/slotsfixture"
)

func choosePlanEngine(t *testing.T, claude func(backend) provider.Backend) *core.Engine {
	t.Helper()
	script := &chooseScript{args: map[string]string{"claude": `{"plan":"claude","scope":"conversation"}`}, offered: map[string]bool{}, helper: make(chan struct{})}
	backends := map[provider.Name]provider.Backend{provider.OpenAI: backend{script.complete}}
	if claude != nil {
		backends[provider.Anthropic] = claude(backend{script.complete})
	}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: t.TempDir(), Credentials: credentials{}, Backends: backends}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	var slots []modelroster.Slot
	if err := json.Unmarshal([]byte(slotsfixture.Recommended), &slots); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Roster.SetSlots(t.Context(), slots); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestChoosePlanClaudeFollowsItsSignInAndPlan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	signedIn := func(err error) func(backend) provider.Backend {
		return func(b backend) provider.Backend { return claudeCode{b, claudeLogin(err)} }
	}
	sonnet := modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-6", Effort: "xhigh"}
	for name, tc := range map[string]struct {
		claude func(backend) provider.Backend
		used   float64
		reason string
	}{
		"signed in":      {signedIn(nil), 0, ""},
		"plan has room":  {signedIn(nil), 90, ""},
		"plan stopped":   {signedIn(nil), 98, modelroster.ChoicePlanStopped},
		"signed out":     {signedIn(provider.ErrCredentials), 0, modelroster.ChoiceSignInNeeded},
		"app missing":    {signedIn(claudeMissing), 0, modelroster.ChoiceSignInNeeded},
		"route off":      {func(b backend) provider.Backend { return claudeCodeOff{b} }, 0, modelroster.ChoiceSignInNeeded},
		"no Claude here": {nil, 0, modelroster.ChoiceSignInNeeded},
	} {
		t.Run(name, func(t *testing.T) {
			e := choosePlanEngine(t, tc.claude)
			if tc.used > 0 {
				if err := e.Quota.Record(quota.Status{Provider: "anthropic", Auth: "oauth", Source: "query", ObservedAt: time.Now().UTC(),
					Windows: []quota.Window{{Name: "weekly", UsedPercent: tc.used}}}); err != nil {
					t.Fatal(err)
				}
			}
			run, got, failed := chooseRun(t, e, "claude", false)
			route := chooseRoute(t, e, run)
			if tc.reason == "" {
				if failed || got.Result != "changed" || got.Provider != "anthropic" || got.Model != sonnet.Model || route == nil || *route != sonnet {
					t.Fatalf("%+v failed=%t route=%+v", got, failed, route)
				}
				return
			}
			if failed || got.Result != "refused" || got.Reason != tc.reason || got.Provider != "anthropic" || route != nil {
				t.Fatalf("%+v failed=%t route=%+v", got, failed, route)
			}
		})
	}
}
