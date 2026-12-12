package access_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

type routeVault struct {
	mu     sync.Mutex
	values map[string]provider.Credential
}

func (v *routeVault) Load(_ context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	value, exists := v.values[string(name)+"/"+string(mode)]
	if !exists {
		return provider.Credential{}, provider.ErrCredentials
	}
	return value, nil
}

func (v *routeVault) Save(_ context.Context, name provider.Name, value provider.Credential) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.values[string(name)+"/"+string(value.Mode)] = value
	return nil
}

func (v *routeVault) Delete(_ context.Context, name provider.Name, mode provider.AuthMode) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.values, string(name)+"/"+string(mode))
	return nil
}

func (v *routeVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, exists := v.values[string(name)+"/"+string(mode)]
	return exists, nil
}

func TestRefreshDoesNotBlockAnotherProviderOrCredentialMode(t *testing.T) {
	store := &routeVault{values: map[string]provider.Credential{
		"openai/oauth":    {Mode: provider.OAuth, AccessToken: "expired-a", RefreshToken: "refresh-a", ExpiresAt: time.Unix(1, 0)},
		"openai/api-key":  {Mode: provider.APIKey, AccessToken: "key-a"},
		"anthropic/oauth": {Mode: provider.OAuth, AccessToken: "fresh-b", ExpiresAt: time.Now().Add(time.Hour)},
	}}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	adapter := backend{refresh: func(ctx context.Context, _ provider.Credential) (provider.Credential, error) {
		close(entered)
		select {
		case <-release:
			return provider.Credential{Mode: provider.OAuth, AccessToken: "fresh-a", ExpiresAt: time.Now().Add(time.Hour)}, nil
		case <-ctx.Done():
			return provider.Credential{}, ctx.Err()
		}
	}}
	manager := access.New(store, map[provider.Name]provider.Backend{provider.OpenAI: adapter})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	refreshed := make(chan error, 1)
	go func() {
		_, err := manager.Get(ctx, provider.OpenAI, provider.OAuth)
		refreshed <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("controlled OAuth refresh did not start")
	}
	results := make(chan error, 3)
	go func() {
		configured, err := manager.Configured(provider.OpenAI, provider.OAuth)
		if err == nil && !configured {
			err = errors.New("refresh hid an existing credential")
		}
		results <- err
	}()
	for _, other := range []struct {
		name  provider.Name
		mode  provider.AuthMode
		token string
	}{{provider.OpenAI, provider.APIKey, "key-a"}, {provider.Anthropic, provider.OAuth, "fresh-b"}} {
		go func() {
			value, err := manager.Get(ctx, other.name, other.mode)
			if err == nil && value.AccessToken != other.token {
				err = errors.New("another route returned the wrong credential")
			}
			results <- err
		}()
	}
	for range 3 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("an unrelated credential lookup waited for another provider's refresh")
		}
	}
	unblock()
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
}

func TestCancelledCredentialWaitDoesNotWaitForRefreshCompletion(t *testing.T) {
	store := &routeVault{values: map[string]provider.Credential{
		"openai/oauth": {Mode: provider.OAuth, AccessToken: "expired", RefreshToken: "refresh", ExpiresAt: time.Unix(1, 0)},
	}}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	adapter := backend{refresh: func(ctx context.Context, _ provider.Credential) (provider.Credential, error) {
		close(entered)
		select {
		case <-release:
			return provider.Credential{Mode: provider.OAuth, AccessToken: "fresh", ExpiresAt: time.Now().Add(time.Hour)}, nil
		case <-ctx.Done():
			return provider.Credential{}, ctx.Err()
		}
	}}
	manager := access.New(store, map[provider.Name]provider.Backend{provider.OpenAI: adapter})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	refreshed := make(chan error, 1)
	go func() {
		_, err := manager.Get(ctx, provider.OpenAI, provider.OAuth)
		refreshed <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("controlled refresh did not start")
	}
	waitCtx, stopWaiting := context.WithCancel(ctx)
	waiter := make(chan error, 1)
	go func() {
		_, err := manager.Get(waitCtx, provider.OpenAI, provider.OAuth)
		waiter <- err
	}()
	stopWaiting()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled credential waiter returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("cancelled waiter remained behind a network refresh")
	}
	unblock()
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
}
