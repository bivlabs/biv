package access

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"

	"github.com/bivlabs/biv/core/internal/provider"
)

func CreateEnvelope(ctx context.Context, config Config) (err error) {
	if config.Vault == nil {
		return provider.ErrInvalidInput
	}
	s, err := openStore(config.Directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.close()) }()
	if _, exists, err := s.readEnvelope(); err != nil {
		return err
	} else if exists {
		return os.ErrExist
	}
	key := signingKey(randomID())
	m := newManager(config.Vault, config.Backends, key.fingerprint)
	defer m.Close()
	for route := range m.routes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.ensureRoute(route.name, route.mode); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(controlFile{Version: 1, Key: string(key), controlData: m.data})
	if err != nil {
		return err
	}
	return s.createEnvelope(raw)
}

func openManager(ctx context.Context, config Config, store metadataStore, fingerprint func(ChangeInput) (string, error)) (*Manager, error) {
	data, exists, err := store.load()
	if err != nil || !exists {
		return nil, errors.Join(ErrRecoveryRequired, err, store.close())
	}
	m := newManager(config.Vault, config.Backends, fingerprint)
	m.store = store
	m.data = data
	changed := false
	for route := range m.routes {
		if err := ctx.Err(); err != nil {
			_ = m.Close()
			return nil, err
		}
		present, err := m.vault.Configured(route.name, route.mode)
		if err != nil {
			_ = m.Close()
			return nil, ErrRecoveryRequired
		}
		key := routeKey(route.name, route.mode)
		state := m.data.Routes[key]
		if state.Snapshot.Configured != present || state.Pending {
			state.Snapshot.AuthState = RecoveryRequired
			m.data.Routes[key] = state
			changed = true
		}
	}
	if changed {
		if err := m.persistLocked(); err != nil {
			_ = m.Close()
			return nil, err
		}
	}
	return m, nil
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		m.mu.Unlock()
		m.workers.Wait()
		unlock, _ := m.mutations.acquire(context.Background())
		defer unlock()
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.store != nil {
			m.closeErr = m.store.close()
		}
	})
	return m.closeErr
}

func (m *Manager) ensureRoute(name provider.Name, mode provider.AuthMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	key := routeKey(name, mode)
	if _, ok := m.data.Routes[key]; ok {
		return nil
	}
	present, err := m.vault.Configured(name, mode)
	if err != nil {
		return err
	}
	m.data.Routes[key] = routeState{Snapshot: newSnapshot(name, mode, present)}
	return nil
}

func (m *Manager) snapshotLocked(name provider.Name, mode provider.AuthMode) Snapshot {
	key := routeKey(name, mode)
	s := copySnapshot(m.data.Routes[key].Snapshot)
	s.ActiveUses = m.active[key]
	if m.failed || m.data.Routes[key].Pending {
		s.AuthState = RecoveryRequired
	}
	return s
}

func (m *Manager) usableLocked(name provider.Name, mode provider.AuthMode) error {
	if m.closed {
		return ErrClosed
	}
	s := m.snapshotLocked(name, mode)
	if s.AuthState == RecoveryRequired {
		return ErrRecoveryRequired
	}
	return nil
}

func (m *Manager) persistLocked() error {
	if m.changed != nil {
		close(m.changed)
		m.changed = nil
	}
	if m.store == nil {
		return nil
	}
	if err := m.store.save(m.data); err != nil {
		m.failed = true
		return ErrRecoveryRequired
	}
	return nil
}

func (m *Manager) Changed() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed == nil {
		m.changed = make(chan struct{})
	}
	return m.changed
}

func (m *Manager) Status(ctx context.Context, name provider.Name, mode provider.AuthMode) (Snapshot, error) {
	unlock, err := m.lockRoute(ctx, name, mode)
	if err != nil {
		return Snapshot{}, err
	}
	defer unlock()
	if err := m.ensureRoute(name, mode); err != nil {
		return Snapshot{}, err
	}
	present, err := m.vault.Configured(name, mode)
	if err != nil {
		return Snapshot{}, ErrRecoveryRequired
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Snapshot{}, ErrClosed
	}
	s := m.snapshotLocked(name, mode)
	if present != s.Configured && s.AuthState != RecoveryRequired {
		state := m.data.Routes[routeKey(name, mode)]
		state.Snapshot.AuthState = RecoveryRequired
		m.data.Routes[routeKey(name, mode)] = state
		if err := m.persistLocked(); err != nil {
			return Snapshot{}, err
		}
		s.AuthState = RecoveryRequired
	}
	s.Configured = present
	return s, nil
}

func (m *Manager) Acquire(ctx context.Context, name provider.Name, mode provider.AuthMode, expectedBindingID string) (Snapshot, func(), error) {
	unlock, err := m.lockRoute(ctx, name, mode)
	if err != nil {
		return Snapshot{}, nil, err
	}
	defer unlock()
	if err := m.ensureRoute(name, mode); err != nil {
		return Snapshot{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usableLocked(name, mode); err != nil {
		return Snapshot{}, nil, err
	}
	s := m.snapshotLocked(name, mode)
	if expectedBindingID != "" && s.BindingID != expectedBindingID {
		return Snapshot{}, nil, ErrBindingMismatch
	}
	if !s.Configured {
		return Snapshot{}, nil, provider.ErrCredentials
	}
	if s.AuthState == ReauthRequired {
		return Snapshot{}, nil, provider.ErrAuthentication
	}
	key := routeKey(name, mode)
	m.active[key]++
	s.ActiveUses++
	var once sync.Once
	release := func() { once.Do(func() { m.mu.Lock(); m.active[key]--; m.mu.Unlock() }) }
	return s, release, nil
}
