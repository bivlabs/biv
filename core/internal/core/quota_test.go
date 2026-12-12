package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPlanWindowsAProviderReportsAreKeptForTheRunsRoute(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	reported := &provider.Quota{Windows: []provider.QuotaWindow{
		{Name: "primary", UsedPercent: 81.5, Minutes: 300, ResetAt: reset},
		{Name: "secondary", UsedPercent: 12, Minutes: 10080}}}
	for _, scenario := range []struct {
		name, source string
		answer       func() (provider.Turn, error)
	}{
		{"answered", "response", func() (provider.Turn, error) { return provider.Turn{Text: "done", Quota: reported}, nil }},
		{"refused", "failure", func() (provider.Turn, error) {
			return provider.Turn{}, &provider.HTTPError{Status: 429, Code: "usage_limit_reached", Quota: reported}
		}},
		{"silent", "", func() (provider.Turn, error) { return provider.Turn{Text: "done"}, nil }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) { return scenario.answer() }}
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input := request(t)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if (final.State == core.Completed) == (scenario.source == "failure") {
				t.Fatalf("run ended as %v: %v", final.State, final.Error)
			}
			statuses, err := engine.Quota.List()
			if err != nil {
				t.Fatal(err)
			}
			if scenario.source == "" {
				if len(statuses) != 0 {
					t.Fatalf("a response without plan windows was recorded: %+v", statuses)
				}
				return
			}
			if len(statuses) != 1 {
				t.Fatalf("recorded %d statuses", len(statuses))
			}
			got := statuses[0]
			if got.Provider != string(input.Provider) || got.Auth != string(input.Auth) ||
				got.BindingID != final.Request.AuthBindingID || got.Source != scenario.source || got.ObservedAt.IsZero() ||
				len(got.Windows) != 2 || got.Windows[0].Name != "primary" || got.Windows[0].UsedPercent != 81.5 ||
				got.Windows[0].Minutes != 300 || got.Windows[0].ResetAt == nil || !got.Windows[0].ResetAt.Equal(reset) ||
				got.Windows[1].Minutes != 10080 || got.Windows[1].ResetAt != nil {
				t.Fatalf("recorded %+v", got)
			}
		})
	}
}

type quotaBackend struct {
	backend
	read func(provider.Credential) (*provider.Quota, error)
}

func (b quotaBackend) ReadQuota(_ context.Context, credential provider.Credential) (*provider.Quota, error) {
	return b.read(credential)
}

func TestQueryQuotaAsksTheProviderOnlyWhenItsRecordIsOld(t *testing.T) {
	var asked atomic.Int32
	adapter := quotaBackend{read: func(credential provider.Credential) (*provider.Quota, error) {
		asked.Add(1)
		if credential.AccessToken == "" || credential.Mode != provider.OAuth {
			return nil, errors.New("the read did not get the subscription credential")
		}
		return &provider.Quota{Windows: []provider.QuotaWindow{{Name: "primary", UsedPercent: 40, Minutes: 300}}}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: backend{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	query := core.QuotaQuery{Provider: provider.OpenAI, Auth: provider.OAuth}
	first, err := engine.QueryQuota(t.Context(), query)
	if err != nil || first.Source != "query" || first.Provider != string(provider.OpenAI) ||
		first.Auth != string(provider.OAuth) || len(first.Windows) != 1 || first.Windows[0].UsedPercent != 40 {
		t.Fatalf("the provider's answer was not returned: %+v, %v", first, err)
	}
	again, err := engine.QueryQuota(t.Context(), query)
	if err != nil || asked.Load() != 1 || !again.ObservedAt.Equal(first.ObservedAt) {
		t.Fatalf("a fresh record did not answer the query: asked %d times, %v", asked.Load(), err)
	}
	old := first
	old.ObservedAt = time.Now().Add(-45 * time.Second).UTC()
	if err := engine.Quota.Record(old); err != nil {
		t.Fatal(err)
	}
	refreshed, err := engine.QueryQuota(t.Context(), query)
	if err != nil || asked.Load() != 2 || !refreshed.ObservedAt.After(old.ObservedAt) {
		t.Fatalf("an old record was not refreshed: asked %d times, %v", asked.Load(), err)
	}
	for _, refused := range []core.QuotaQuery{
		{Provider: provider.OpenAI, Auth: provider.APIKey},
		{Provider: provider.Anthropic, Auth: provider.OAuth},
	} {
		if _, err := engine.QueryQuota(t.Context(), refused); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%+v was asked for plan windows: %v", refused, err)
		}
	}
	if asked.Load() != 2 {
		t.Fatalf("a refused query reached the provider: asked %d times", asked.Load())
	}
}
