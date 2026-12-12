package access_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

type vault struct {
	value provider.Credential
	saves int
}

func (v *vault) Load(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	return v.value, nil
}
func (v *vault) Save(_ context.Context, _ provider.Name, value provider.Credential) error {
	v.value, v.saves = value, v.saves+1
	return nil
}
func (*vault) Delete(context.Context, provider.Name, provider.AuthMode) error {
	return errors.New("unexpected credential deletion")
}
func (*vault) Configured(provider.Name, provider.AuthMode) (bool, error) {
	return true, nil
}

type backend struct {
	provider.Backend
	refresh func(context.Context, provider.Credential) (provider.Credential, error)
}

func (b backend) RefreshOAuth(ctx context.Context, previous provider.Credential) (provider.Credential, error) {
	return b.refresh(ctx, previous)
}

func TestExpiredAndRejectedCredentialsShareSerializedRotation(t *testing.T) {
	old := provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "refresh-old", ExpiresAt: time.Unix(1, 0)}
	store := &vault{value: old}
	started, release := make(chan struct{}), make(chan struct{})
	var refreshes atomic.Int32
	fresh := provider.Credential{Mode: provider.OAuth, AccessToken: "fresh", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}
	adapter := backend{refresh: func(ctx context.Context, previous provider.Credential) (provider.Credential, error) {
		if refreshes.Add(1) != 1 || previous.RefreshToken != old.RefreshToken {
			return provider.Credential{}, errors.New("rotation attempted twice or on a different record")
		}
		close(started)
		select {
		case <-release:
			return fresh, nil
		case <-ctx.Done():
			return provider.Credential{}, ctx.Err()
		}
	}}
	manager := access.New(store, map[provider.Name]provider.Backend{provider.OpenAI: adapter})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	results := make(chan error, 2)
	go func() {
		got, err := manager.Get(ctx, provider.OpenAI, provider.OAuth)
		if err == nil && got.AccessToken != fresh.AccessToken {
			err = errors.New("expiry refresh did not return the replacement")
		}
		results <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("refresh did not start")
	}
	go func() {
		got, err := manager.Refresh(ctx, provider.OpenAI, old)
		if err == nil && got.AccessToken != fresh.AccessToken {
			err = errors.New("rejected-token refresh did not reuse the completed rotation")
		}
		results <- err
	}()
	close(release)
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("serialized credential refresh did not finish")
		}
	}
	if refreshes.Load() != 1 || store.saves != 1 || store.value.RefreshToken != fresh.RefreshToken {
		t.Fatal("concurrent refresh overwrote or repeated credential rotation")
	}
}
