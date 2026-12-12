package core_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type catalogBackend struct {
	backend
	catalog func(context.Context, provider.Credential) (provider.ModelCatalog, error)
}

func (b catalogBackend) ModelCatalog(ctx context.Context, credential provider.Credential) (provider.ModelCatalog, error) {
	return b.catalog(ctx, credential)
}

func TestModelCatalogKeepsItsBindingAndSlotUntilCancelledProviderReturns(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	entered := make(chan provider.Credential, 1)
	cancelled, finish := make(chan struct{}), make(chan struct{})
	adapter := catalogBackend{catalog: func(callCtx context.Context, credential provider.Credential) (provider.ModelCatalog, error) {
		entered <- credential
		<-callCtx.Done()
		close(cancelled)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return provider.ModelCatalog{}, callCtx.Err()
	}}
	engine, auth, _ := boundEngine(t, adapter)
	before, err := auth.Status(ctx, provider.OpenAI, provider.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	query := core.ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.APIKey}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := engine.ModelCatalog(callCtx, query)
		result <- err
	}()
	select {
	case credential := <-entered:
		if credential.Mode != query.Auth || credential.BindingID != before.BindingID || credential.AccessToken != "fixture-before" {
			t.Fatal("catalog escaped the acquired credential binding")
		}
	case <-ctx.Done():
		t.Fatal("catalog did not enter provider")
	}
	cancel()
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("catalog did not forward cancellation")
	}
	snapshot := engine.ModelScheduling("")
	if len(snapshot.Active) != 1 || snapshot.Active[0].Purpose != "model_catalog" ||
		snapshot.Active[0].Provider != query.Provider || snapshot.Active[0].Auth != query.Auth ||
		snapshot.Active[0].BindingID != before.BindingID {
		t.Fatalf("catalog lost its admission before provider return: %+v", snapshot)
	}
	change := access.ChangeInput{RequestID: "replace-catalog-account", Provider: provider.OpenAI, Mode: provider.APIKey,
		ExpectedRevision: before.Revision, Operation: access.Set,
		Credential: provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-after"}}
	if _, err := auth.Change(ctx, change); !errors.Is(err, access.ErrInUse) {
		t.Fatalf("in-flight catalog allowed credential replacement: %v", err)
	}
	close(finish)
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("catalog changed cancellation error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("catalog did not return")
	}
	if snapshot := engine.ModelScheduling(""); len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatalf("catalog retained scheduler capacity: %+v", snapshot)
	}
	if _, err := auth.Change(ctx, change); err != nil {
		t.Fatalf("finished catalog retained credential lease: %v", err)
	}
	if len(engine.List()) != 0 {
		t.Fatal("read-only catalog created an execution")
	}
}

func TestModelCatalogBackoffQueuesAndCancelsWithoutAnotherProviderAttempt(t *testing.T) {
	var attempts atomic.Int32
	failure := &provider.HTTPError{Status: http.StatusTooManyRequests, HasRetryAfter: true, RetryAfter: time.Hour}
	engine, auth, _ := boundEngine(t, catalogBackend{
		catalog: func(context.Context, provider.Credential) (provider.ModelCatalog, error) {
			attempts.Add(1)
			return provider.ModelCatalog{}, failure
		},
	})
	query := core.ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.APIKey}
	if _, err := engine.ModelCatalog(t.Context(), query); !errors.Is(err, failure) {
		t.Fatalf("catalog changed provider error: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := engine.ModelCatalog(ctx, query); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("catalog ignored route backoff or cancellation: %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatal("backoff reached provider again")
	}
	if snapshot := engine.ModelScheduling(""); len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatalf("cancelled catalog retained scheduler state: %+v", snapshot)
	}
	before, err := auth.Status(t.Context(), provider.OpenAI, provider.APIKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Change(t.Context(), access.ChangeInput{RequestID: "logout-after-backoff",
		Provider: provider.OpenAI, Mode: provider.APIKey, ExpectedRevision: before.Revision, Operation: access.Delete}); err != nil {
		t.Fatalf("backoff cancellation retained credential binding: %v", err)
	}
}

func TestModelCatalogRejectsImplicitRoutesBeforeCredentialAcquisition(t *testing.T) {
	var attempts atomic.Int32
	engine, auth, _ := boundEngine(t, catalogBackend{
		catalog: func(context.Context, provider.Credential) (provider.ModelCatalog, error) {
			attempts.Add(1)
			return provider.ModelCatalog{}, nil
		},
	})
	for _, query := range []core.ModelCatalogQuery{
		{}, {Provider: provider.OpenAI}, {Auth: provider.APIKey},
		{Provider: "other", Auth: provider.APIKey}, {Provider: provider.OpenAI, Auth: "automatic"},
		{Provider: provider.Anthropic, Auth: provider.OAuth},
	} {
		if _, err := engine.ModelCatalog(t.Context(), query); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid or unavailable route was accepted: %+v %v", query, err)
		}
	}
	if attempts.Load() != 0 {
		t.Fatal("invalid route reached a backend")
	}
	select {
	case <-auth.released:
		t.Fatal("invalid route acquired a credential lease")
	default:
	}
}
