package access

import (
	"context"

	"github.com/bivlabs/biv/core/internal/provider"
)

type credentialRoute struct {
	name provider.Name
	mode provider.AuthMode
}

type credentialLock chan struct{}

func newCredentialLock() credentialLock {
	lock := make(credentialLock, 1)
	lock <- struct{}{}
	return lock
}

func (lock credentialLock) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-lock:
	}
	unlock := func() { lock <- struct{}{} }
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func (m *Manager) lockRoute(ctx context.Context, name provider.Name, mode provider.AuthMode) (func(), error) {
	lock, ok := m.routes[credentialRoute{name, mode}]
	if !ok {
		return nil, provider.ErrInvalidInput
	}
	return lock.acquire(ctx)
}
