package access

import (
	"context"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (m *Manager) Inspect(ctx context.Context, name provider.Name, mode provider.AuthMode) (Snapshot, error) {
	unlock, err := m.lockRoute(ctx, name, mode)
	if err != nil {
		return Snapshot{}, err
	}
	defer unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return Snapshot{}, ErrClosed
	}
	present, presenceErr := m.vault.Configured(name, mode)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Snapshot{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if presenceErr != nil {
		return Snapshot{}, ErrRecoveryRequired
	}
	key := routeKey(name, mode)
	state, initialized := m.data.Routes[key]
	s := copySnapshot(state.Snapshot)
	if !initialized {
		s = Snapshot{Provider: name, Mode: mode, AuthState: NotConfigured}
		if present {
			s.AuthState = Unverified
		}
	}
	if m.failed || state.Pending || initialized && s.Configured != present {
		s.AuthState = RecoveryRequired
	}
	s.Configured = present
	s.ActiveUses = m.active[key]
	return s, nil
}
