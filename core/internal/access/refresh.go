package access

import (
	"context"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type refreshFlight struct {
	bindingID  string
	done       chan struct{}
	credential provider.Credential
	err        error
}

func waitRefresh(ctx context.Context, flight *refreshFlight) (provider.Credential, error) {
	select {
	case <-ctx.Done():
		return provider.Credential{}, ctx.Err()
	case <-flight.done:
		if err := ctx.Err(); err != nil {
			return provider.Credential{}, err
		}
		return flight.credential, flight.err
	}
}

func (m *Manager) startRefresh(name provider.Name, credential provider.Credential) (*refreshFlight, error) {
	route := credentialRoute{name, provider.OAuth}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usableLocked(name, provider.OAuth); err != nil {
		return nil, err
	}
	if flight := m.flights[route]; flight != nil && flight.bindingID == credential.BindingID {
		return flight, nil
	}
	backend, ok := m.backends[name]
	if !ok {
		return nil, provider.ErrInvalidInput
	}
	flight := &refreshFlight{bindingID: credential.BindingID, done: make(chan struct{})}
	m.flights[route] = flight
	m.workers.Go(func() {
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
		defer cancel()
		refreshed, err := backend.RefreshOAuth(ctx, credential)
		unlock, lockErr := m.lockRoute(ctx, name, provider.OAuth)
		if lockErr != nil {
			flight.err = lockErr
		} else {
			defer unlock()
			flight.credential, flight.err = m.finishRefreshLocked(ctx, name, credential, refreshed, err)
		}
		m.mu.Lock()
		if m.flights[route] == flight {
			delete(m.flights, route)
		}
		close(flight.done)
		m.mu.Unlock()
	})
	return flight, nil
}

func (m *Manager) finishRefreshLocked(ctx context.Context, name provider.Name, previous, refreshed provider.Credential, refreshErr error) (provider.Credential, error) {
	key := routeKey(name, provider.OAuth)
	m.mu.Lock()
	err := m.usableLocked(name, provider.OAuth)
	state := m.data.Routes[key]
	m.mu.Unlock()
	if err != nil {
		return provider.Credential{}, err
	}
	if state.Snapshot.BindingID != previous.BindingID || !state.Snapshot.Configured {
		return provider.Credential{}, ErrBindingMismatch
	}
	if refreshErr == nil && (!validateCredential(refreshed) || refreshed.Mode != provider.OAuth) {
		refreshErr = provider.ErrAuthentication
	}
	if refreshErr == nil && refreshed.AccountID != previous.AccountID {
		refreshErr = ErrBindingMismatch
	}
	if refreshErr != nil {
		if errors.Is(refreshErr, provider.ErrAuthentication) || errors.Is(refreshErr, ErrBindingMismatch) {
			m.mu.Lock()
			state.Snapshot.AuthState = ReauthRequired
			m.data.Routes[key] = state
			err = m.persistLocked()
			m.mu.Unlock()
			if err != nil {
				return provider.Credential{}, err
			}
		}
		return provider.Credential{}, refreshErr
	}
	commit, err := m.mutations.acquire(ctx)
	if err != nil {
		return provider.Credential{}, err
	}
	defer commit()
	m.mu.Lock()
	if err := m.usableLocked(name, provider.OAuth); err != nil {
		m.mu.Unlock()
		return provider.Credential{}, err
	}
	state.Pending = true
	m.data.Routes[key] = state
	err = m.persistLocked()
	m.mu.Unlock()
	if err != nil {
		return provider.Credential{}, err
	}
	refreshed.BindingID = ""
	if err := m.vault.Save(ctx, name, refreshed); err != nil {
		return provider.Credential{}, ErrRecoveryRequired
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state.Pending = false
	state.Snapshot.AuthState = RefreshVerified
	state.Snapshot.ExpiresAt = nil
	if !refreshed.ExpiresAt.IsZero() {
		expiry := refreshed.ExpiresAt.UTC()
		state.Snapshot.ExpiresAt = &expiry
	}
	now := time.Now().UTC()
	state.Snapshot.LastVerifiedAt = &now
	m.data.Routes[key] = state
	if err := m.persistLocked(); err != nil {
		return provider.Credential{}, err
	}
	refreshed.BindingID = previous.BindingID
	return refreshed, nil
}
