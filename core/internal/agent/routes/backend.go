package routes

import (
	"context"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type Owner struct {
	backends      map[provider.Name]provider.Backend
	now           func() time.Time
	availability  func(provider.Name, provider.AuthMode) string
	routeMu       sync.Mutex
	oauthBackends atomic.Pointer[map[provider.Name]provider.Backend]

	signInCheck      sync.Mutex
	signInMu         sync.Mutex
	signIns          map[subscriptionRoute]routeSignIn
	signInChanged    chan struct{}
	signInGeneration uint64
}

func New(backends, overrides map[provider.Name]provider.Backend, now func() time.Time, availability func(provider.Name, provider.AuthMode) string) *Owner {
	r := &Owner{backends: backends, now: now, availability: availability,
		signIns: make(map[subscriptionRoute]routeSignIn), signInChanged: make(chan struct{})}
	oauth := maps.Clone(overrides)
	if oauth == nil {
		oauth = map[provider.Name]provider.Backend{}
	}
	r.oauthBackends.Store(&oauth)
	return r
}

type routeKey struct{}

type pinnedRoute struct {
	name    provider.Name
	auth    provider.AuthMode
	backend provider.Backend
}

func WithRoute(ctx context.Context, name provider.Name, auth provider.AuthMode, backend provider.Backend) context.Context {
	return context.WithValue(ctx, routeKey{}, pinnedRoute{name, auth, backend})
}

func (r *Owner) SetOAuthBackend(name provider.Name, backend provider.Backend) {
	r.routeMu.Lock()
	defer r.routeMu.Unlock()
	next := maps.Clone(*r.oauthBackends.Load())
	if backend == nil {
		delete(next, name)
	} else {
		next[name] = backend
	}
	r.oauthBackends.Store(&next)
	r.staleSignIn(subscriptionRoute{name, provider.OAuth})
}

func (r *Owner) Backend(ctx context.Context, name provider.Name, auth provider.AuthMode) (provider.Backend, error) {
	if pin, ok := ctx.Value(routeKey{}).(pinnedRoute); ok && pin.name == name && pin.auth == auth {
		return pin.backend, nil
	}
	base := r.backends[name]
	if auth == provider.OAuth {
		if backend, ok := (*r.oauthBackends.Load())[name]; ok {
			return backend, nil
		}
		if elsewhere, ok := base.(provider.OAuthElsewhere); ok {
			return nil, elsewhere.OAuthOff()
		}
	}
	return base, nil
}

func (r *Owner) OwnLogin(ctx context.Context, name provider.Name, auth provider.AuthMode) (provider.OwnLogin, bool, error) {
	backend, err := r.Backend(ctx, name, auth)
	if err != nil {
		return nil, false, err
	}
	own, ok := backend.(provider.OwnLogin)
	return own, ok, nil
}
