package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ownBackend struct {
	backend
	binding string
	ended   chan string
}

func (b ownBackend) Login(context.Context) (string, error) {
	if b.binding == "" {
		return "", provider.ErrCredentials
	}
	return b.binding, nil
}

func (b ownBackend) EndRun(id string) { b.ended <- id }

func (ownBackend) SignInCommand() string { return "sign in here" }

func (ownBackend) DescribeName(model string) provider.ModelInfo {
	return provider.ModelInfo{RequestedModel: model, Model: model, ReasoningEfforts: []string{"high"}, Native: json.RawMessage("{}")}
}

type refusedCredentials struct{}

var errStoredCredential = errors.New("a stored credential was read")

func (refusedCredentials) Get(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{}, errStoredCredential
}

func ownLoginEngine(t *testing.T, own ownBackend) *core.Engine {
	t.Helper()
	direct := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{}, errors.New("the direct adapter served the subscription route")
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: refusedCredentials{},
		Backends:      map[provider.Name]provider.Backend{provider.OpenAI: direct},
		OAuthBackends: map[provider.Name]provider.Backend{provider.OpenAI: own}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}

func TestAnOAuthRouteServedByABackendWithItsOwnLoginReadsNoStoredCredential(t *testing.T) {
	seen, ended := make(chan provider.Input, 2), make(chan string, 2)
	engine := ownLoginEngine(t, ownBackend{backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- in
		return provider.Turn{Text: "done", Quota: &provider.Quota{Windows: []provider.QuotaWindow{
			{Name: "seven_day", UsedPercent: 68, Minutes: 10080}}}}, nil
	}}, binding: "own-account", ended: ended})
	input := request(t)
	input.Auth = provider.OAuth
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	got := <-seen
	if final.State != core.Completed || final.Request.AuthBindingID != "own-account" || got.RunID != string(run.ID) ||
		got.Credential.BindingID != "own-account" || got.Credential.AccessToken != "" {
		t.Fatalf("run ended %v (%s) bound to %q; the backend got run %q and credential %+v",
			final.State, final.Error, final.Request.AuthBindingID, got.RunID, got.Credential)
	}
	select {
	case id := <-ended:
		if id != string(run.ID) {
			t.Fatalf("the backend was told run %q ended", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the backend was not told the run ended")
	}
	statuses, err := engine.Quota.List()
	if err != nil || len(statuses) != 1 || statuses[0].Auth != "oauth" || statuses[0].BindingID != "own-account" ||
		statuses[0].Windows[0].UsedPercent != 68 {
		t.Fatalf("the plan windows the backend reported were recorded as %+v: %v", statuses, err)
	}
	input.RequestID, input.AuthBindingID = "another-account", "someone-else"
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, access.ErrBindingMismatch) {
		t.Fatalf("a request bound to another account was taken: %v", err)
	}
	input.RequestID, input.AuthBindingID, input.Auth = "api-key", "", provider.APIKey
	direct, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, direct.ID); final.State != core.Failed || !strings.Contains(final.Error, errStoredCredential.Error()) {
		t.Fatalf("the API-key route did not go through its stored credential: %v (%s)", final.State, final.Error)
	}
}

type elsewhere struct{ backend }

func (elsewhere) OAuthOff() error { return provider.ErrClaudeCodeRouteOff }

func TestASwitchedOAuthRouteServesTheNextRunWhileARunInProgressKeepsItsBackend(t *testing.T) {
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: refusedCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: elsewhere{backend{func(context.Context, provider.Input) (provider.Turn, error) {
			return provider.Turn{}, errors.New("the adapter served the OAuth route it leaves to another backend")
		}}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Auth = provider.OAuth
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, provider.ErrClaudeCodeRouteOff) {
		t.Fatalf("a run was taken while the route was off: %v", err)
	}
	if _, err := engine.ModelCatalog(t.Context(), core.ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.OAuth}); !errors.Is(err, provider.ErrClaudeCodeRouteOff) {
		t.Fatalf("models were listed while the route was off: %v", err)
	}
	if _, err := engine.DescribeModel(t.Context(), core.ModelQuery{Provider: provider.OpenAI, Auth: provider.OAuth, Model: "m"}); !errors.Is(err, provider.ErrClaudeCodeRouteOff) {
		t.Fatalf("a model was described while the route was off: %v", err)
	}
	if _, err := engine.QueryQuota(t.Context(), core.QuotaQuery{Provider: provider.OpenAI, Auth: provider.OAuth}); !errors.Is(err, provider.ErrClaudeCodeRouteOff) {
		t.Fatalf("plan windows were asked for while the route was off: %v", err)
	}

	entered, release, ended := make(chan struct{}, 1), make(chan struct{}), make(chan string, 2)
	engine.SetOAuthBackend(provider.OpenAI, ownBackend{backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
		entered <- struct{}{}
		<-release
		return provider.Turn{Text: "done"}, nil
	}}, binding: "own-account", ended: ended})
	input.RequestID = "while-on"
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-t.Context().Done():
		t.Fatal("the run never reached the route's backend")
	}
	engine.SetOAuthBackend(provider.OpenAI, nil)
	input.RequestID = "after-off"
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, provider.ErrClaudeCodeRouteOff) {
		t.Fatalf("a run was taken after the route was turned off: %v", err)
	}
	close(release)
	if final := completed(t, engine, run.ID); final.State != core.Completed || final.Request.AuthBindingID != "own-account" {
		t.Fatalf("the run in progress ended %v (%s) after its route was turned off", final.State, final.Error)
	}
	select {
	case id := <-ended:
		if id != string(run.ID) {
			t.Fatalf("the backend was told run %q ended", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run in progress did not end on the backend it was admitted with")
	}
}

func TestASignedOutOwnLoginRefusesTheRoute(t *testing.T) {
	engine := ownLoginEngine(t, ownBackend{backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{}, errors.New("a signed-out route reached the backend")
	}}, ended: make(chan string, 1)})
	input := request(t)
	input.Auth = provider.OAuth
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, provider.ErrCredentials) {
		t.Fatalf("a signed-out route was taken: %v", err)
	}
}

func TestAZeroOutputLimitIsLeftToABackendThatCannotDescribeModels(t *testing.T) {
	seen := make(chan provider.Input, 2)
	engine := ownLoginEngine(t, ownBackend{backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen <- in
		return provider.Turn{Text: "done"}, nil
	}}, binding: "own-account", ended: make(chan string, 4)})
	input := request(t)
	input.Auth, input.MaxTokens = provider.OAuth, 0
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("a model-maximum request on a route without model metadata ended %v (%s)", final.State, final.Error)
	}
	if got := <-seen; got.MaxTokens != 0 {
		t.Fatalf("the backend was given an output limit of %d instead of applying its own", got.MaxTokens)
	}
	input.RequestID, input.ModelLimits = "with-model-limits", true
	limited, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, limited.ID); final.State != core.Failed {
		t.Fatalf("model limits were applied without model metadata: %v", final.State)
	}
}

func TestARouteThatTakesModelsByNameOffersTheRosterAndDescribesByName(t *testing.T) {
	engine := ownLoginEngine(t, ownBackend{backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{}, errors.New("listing models reached the model")
	}}, binding: "own-account", ended: make(chan string, 1)})
	if _, err := engine.Roster.Put(t.Context(), modelroster.Document{Version: 1, Providers: map[string][]string{"openai": {"first", "second"}}}); err != nil {
		t.Fatal(err)
	}
	catalog, err := engine.ModelCatalog(t.Context(), core.ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.OAuth})
	if err != nil || catalog.Source != "roster" || len(catalog.Models) != 2 || catalog.Models[1].Model != "second" ||
		catalog.Models[1].Auth != provider.OAuth || !slices.Equal(catalog.Models[1].ReasoningEfforts, []string{"high"}) {
		t.Fatalf("the route that takes models by name listed %+v: %v", catalog, err)
	}
	info, err := engine.DescribeModel(t.Context(), core.ModelQuery{Provider: provider.OpenAI, Auth: provider.OAuth, Model: "unlisted"})
	if err != nil || info.Model != "unlisted" || info.Provider != provider.OpenAI || !slices.Equal(info.ReasoningEfforts, []string{"high"}) {
		t.Fatalf("a model was described by name as %+v: %v", info, err)
	}
	if _, err := engine.ModelCatalog(t.Context(), core.ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.APIKey}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a backend that neither lists models nor takes them by name offered a catalog: %v", err)
	}
}
