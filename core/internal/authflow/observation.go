package authflow

import "context"

func appendTransition(t *transaction, state State, reason string) {
	t.record.Info.State, t.record.Info.SanitizedError = state, reason
	t.record.Info.Sequence++
	t.record.Events = append(t.record.Events, Event{Sequence: t.record.Info.Sequence, Info: cloneInfo(t.record.Info)})
	close(t.changed)
	t.changed = make(chan struct{})
}

func (m *Manager) transitionLocked(t *transaction, state State, reason string) error {
	appendTransition(t, state, reason)
	if m.changed != nil {
		close(m.changed)
		m.changed = nil
	}
	return m.persistLocked()
}

func (m *Manager) Pending() (bool, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed == nil {
		m.changed = make(chan struct{})
	}
	for _, t := range m.transactions {
		if !t.record.Info.State.Terminal() {
			return true, m.changed
		}
	}
	return false, m.changed
}

func cloneInfo(info Info) Info {
	if info.Result != nil {
		receipt := *info.Result
		if receipt.Snapshot.ExpiresAt != nil {
			v := *receipt.Snapshot.ExpiresAt
			receipt.Snapshot.ExpiresAt = &v
		}
		if receipt.Snapshot.LastVerifiedAt != nil {
			v := *receipt.Snapshot.LastVerifiedAt
			receipt.Snapshot.LastVerifiedAt = &v
		}
		info.Result = &receipt
	}
	return info
}

func publicInfo(t *transaction) Info {
	info := cloneInfo(t.record.Info)
	if info.State == AwaitingAuthorization {
		info.AuthorizationURL = t.login.URL
	}
	return info
}

func (m *Manager) usableLocked() error {
	if m.closed {
		return ErrClosed
	}
	if m.failed {
		return ErrRecovery
	}
	return nil
}

func (m *Manager) Info(ctx context.Context, id string) (Info, error) {
	info, _, _, err := m.Events(ctx, id, 0)
	return info, err
}

func (m *Manager) Events(ctx context.Context, id string, after uint64) (Info, []Event, <-chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, nil, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usableLocked(); err != nil {
		return Info{}, nil, nil, err
	}
	t := m.transactions[id]
	if t == nil {
		return Info{}, nil, nil, ErrNotFound
	}
	if after > t.record.Info.Sequence {
		return Info{}, nil, nil, ErrInvalid
	}
	events := make([]Event, 0, len(t.record.Events))
	for _, event := range t.record.Events {
		if event.Sequence <= after {
			continue
		}
		event.Info = cloneInfo(event.Info)
		if event.Info.State == AwaitingAuthorization && t.record.Info.State == AwaitingAuthorization {
			event.Info.AuthorizationURL = t.login.URL
		}
		events = append(events, event)
	}
	return publicInfo(t), events, t.changed, nil
}

func (m *Manager) Cancel(ctx context.Context, id string) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	m.mu.Lock()
	if err := m.usableLocked(); err != nil {
		m.mu.Unlock()
		return Info{}, err
	}
	t := m.transactions[id]
	if t == nil {
		m.mu.Unlock()
		return Info{}, ErrNotFound
	}
	m.mu.Unlock()
	t.gate.Lock()
	defer t.gate.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usableLocked(); err != nil {
		return Info{}, err
	}
	if !t.record.Info.State.Terminal() {
		m.stopLocked(t)
		if err := m.transitionLocked(t, Cancelled, "cancelled"); err != nil {
			return Info{}, err
		}
	}
	return publicInfo(t), nil
}
