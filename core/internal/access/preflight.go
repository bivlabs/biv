package access

import (
	"context"
	"time"

	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/provider"
)

type SignInState string

const (
	SignInUsable       SignInState = "usable"
	SignInAbsent       SignInState = "absent"
	SignInLocked       SignInState = "locked"
	SignInTransient    SignInState = "transient"
	SignInUnverifiable SignInState = "unverifiable"
)

type recordProbe interface {
	Probe(context.Context, provider.Name, provider.AuthMode) credentials.ProbeResult
}

func (m *Manager) SubscriptionStatus(ctx context.Context, binding string) SignInState {
	const name, mode = provider.OpenAI, provider.OAuth
	probe, ok := m.vault.(recordProbe)
	if !ok {
		return SignInTransient
	}
	release, err := m.lockRoute(ctx, name, mode)
	if err != nil {
		return SignInTransient
	}
	defer release()
	m.mu.Lock()
	s := m.snapshotLocked(name, mode)
	closed := m.closed
	m.mu.Unlock()
	if closed || s.AuthState == RecoveryRequired || s.Configured && (binding == "" || s.BindingID != binding) {
		return SignInTransient
	}
	if !s.Configured {
		present, err := m.vault.Configured(name, mode)
		m.mu.Lock()
		defer m.mu.Unlock()
		if err == nil && !present && !m.closed && !m.failed && ctx.Err() == nil {
			return SignInAbsent
		}
		return SignInTransient
	}

	result := probe.Probe(ctx, name, mode)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.failed || ctx.Err() != nil {
		return SignInTransient
	}
	switch result.State {
	case credentials.ProbeAbsent:
		return SignInAbsent
	case credentials.ProbeLocked:
		return SignInLocked
	case credentials.ProbeUsable:
		if s.AuthState != ReauthRequired &&
			(result.ExpiresAt.IsZero() || time.Until(result.ExpiresAt) > 30*time.Second) {
			return SignInUsable
		}
	}
	return SignInTransient
}
