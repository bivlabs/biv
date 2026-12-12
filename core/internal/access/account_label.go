package access

import (
	"context"

	"github.com/bivlabs/biv/core/internal/provider"
)

func AccountLabel(ctx context.Context, m *Manager, name provider.Name, mode provider.AuthMode) (string, error) {
	if err := m.ensureRoute(name, mode); err != nil {
		return "", err
	}
	m.mu.Lock()
	unusable := m.usableLocked(name, mode) != nil
	configured := m.snapshotLocked(name, mode).Configured
	m.mu.Unlock()
	if unusable || !configured {
		return "", nil
	}
	credential, err := m.vault.Load(ctx, name, mode)
	if err != nil {
		return "", err
	}
	return credential.AccountLabel, nil
}
