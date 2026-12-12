package authflow

import (
	"context"
	"net"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type fakeBackend struct {
	started       chan struct{}
	release       <-chan struct{}
	ignoreCancel  bool
	exchangeError error
	begins        atomic.Int32
	exchanges     atomic.Int32
	received      chan string
}

func (b *fakeBackend) BeginOAuth(redirect string) (provider.Login, error) {
	b.begins.Add(1)
	u, err := url.Parse(redirect)
	if err != nil {
		return provider.Login{}, err
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", u.Port()))
	if err == nil {
		listener.Close()
		return provider.Login{}, provider.ErrInvalidInput
	}
	verifier, challenge, state := provider.PKCE()
	query := url.Values{"state": {state}, "code_challenge": {challenge}, "redirect_uri": {redirect}}
	return provider.Login{URL: "https://fixture.invalid/authorize?" + query.Encode(),
		State: state, Verifier: verifier, RedirectURI: redirect}, nil
}

func (b *fakeBackend) ExchangeOAuth(ctx context.Context, _ provider.Login, code string) (provider.Credential, error) {
	b.exchanges.Add(1)
	if b.received != nil {
		b.received <- code
	}
	if b.started != nil {
		close(b.started)
	}
	if b.release != nil {
		if b.ignoreCancel {
			<-b.release
		} else {
			select {
			case <-b.release:
			case <-ctx.Done():
				return provider.Credential{}, ctx.Err()
			}
		}
	}
	if b.exchangeError != nil {
		return provider.Credential{}, b.exchangeError
	}
	return provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-access-secret",
		RefreshToken: "fixture-refresh-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (*fakeBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{}, provider.ErrInvalidInput
}
func (*fakeBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
