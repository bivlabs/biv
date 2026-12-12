package access

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

func validateCredential(c provider.Credential) bool {
	if strings.TrimSpace(c.AccessToken) == "" || !utf8.ValidString(c.AccessToken) ||
		!utf8.ValidString(c.RefreshToken) || !utf8.ValidString(c.AccountID) {
		return false
	}
	raw, err := json.Marshal(c)
	defer clear(raw)
	if err != nil || len(raw)+36 > 1<<20 {
		return false
	}
	if c.Mode == provider.APIKey {
		return c.RefreshToken == "" && c.AccountID == "" && c.ExpiresAt.IsZero()
	}
	return c.Mode == provider.OAuth
}

type signingKey string

func (key signingKey) fingerprint(input ChangeInput) (string, error) {
	input.Credential.BindingID = ""
	raw, err := json.Marshal(input)
	if err != nil {
		return "", provider.ErrInvalidInput
	}
	defer clear(raw)
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (m *Manager) LookupChange(ctx context.Context, requestID string) (Receipt, bool, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, false, err
	}
	if !validRequestID(requestID) {
		return Receipt{}, false, provider.ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Receipt{}, false, ErrClosed
	}
	if m.failed {
		return Receipt{}, false, ErrRecoveryRequired
	}
	record, ok := m.data.Requests[requestID]
	if !ok {
		return Receipt{}, false, nil
	}
	if record.Receipt == nil {
		return Receipt{}, false, ErrRecoveryRequired
	}
	return copyReceipt(*record.Receipt), true, nil
}

func (m *Manager) Change(ctx context.Context, input ChangeInput) (Receipt, error) {
	if !validRequestID(input.RequestID) || !validRoute(input.Provider, input.Mode) ||
		(input.Operation != Set && input.Operation != Delete) ||
		(input.Operation == Set && (input.Credential.Mode != input.Mode || !validateCredential(input.Credential))) ||
		(input.Operation == Delete && input.Credential != (provider.Credential{})) {
		return Receipt{}, provider.ErrInvalidInput
	}
	unlock, err := m.lockRoute(ctx, input.Provider, input.Mode)
	if err != nil {
		return Receipt{}, err
	}
	defer unlock()
	if err := m.ensureRoute(input.Provider, input.Mode); err != nil {
		return Receipt{}, err
	}
	return m.changeLocked(ctx, input)
}

func (m *Manager) changeLocked(ctx context.Context, input ChangeInput) (Receipt, error) {
	commit, err := m.mutations.acquire(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer commit()
	key := routeKey(input.Provider, input.Mode)
	m.mu.Lock()
	if m.closed || m.failed {
		err := ErrRecoveryRequired
		if m.closed {
			err = ErrClosed
		}
		m.mu.Unlock()
		return Receipt{}, err
	}
	fingerprint, err := m.fingerprint(input)
	if err != nil {
		m.mu.Unlock()
		return Receipt{}, err
	}
	if old, ok := m.data.Requests[input.RequestID]; ok {
		m.mu.Unlock()
		if old.Fingerprint != fingerprint {
			return Receipt{}, ErrRequestConflict
		}
		if old.Receipt == nil {
			return Receipt{}, ErrRecoveryRequired
		}
		return copyReceipt(*old.Receipt), nil
	}
	state := m.data.Routes[key]
	if err := m.usableLocked(input.Provider, input.Mode); err != nil {
		m.mu.Unlock()
		return Receipt{}, err
	}
	if state.Snapshot.Revision != input.ExpectedRevision {
		m.mu.Unlock()
		return Receipt{}, ErrRevisionConflict
	}
	if count := m.active[key]; count != 0 {
		m.mu.Unlock()
		return Receipt{}, &InUseError{Count: count}
	}
	if len(m.data.Requests) >= maxRequests || state.Snapshot.Revision == math.MaxUint64 {
		m.mu.Unlock()
		return Receipt{}, ErrStateFull
	}
	next := Snapshot{Provider: input.Provider, Mode: input.Mode, Revision: state.Snapshot.Revision + 1, AuthState: NotConfigured}
	if input.Operation == Set {
		next.Configured, next.BindingID, next.AuthState = true, randomID(), Unverified
		if !input.Credential.ExpiresAt.IsZero() {
			expiry := input.Credential.ExpiresAt.UTC()
			next.ExpiresAt = &expiry
		}
	}
	receipt := Receipt{RequestID: input.RequestID, Operation: input.Operation, Snapshot: next, ProviderRevocation: "not_performed"}
	state.Pending = true
	m.data.Routes[key] = state
	record := requestRecord{Fingerprint: fingerprint, Route: key}
	m.data.Requests[input.RequestID] = record
	err = m.persistLocked()
	m.mu.Unlock()
	if err != nil {
		return Receipt{}, err
	}
	if input.Operation == Set {
		credential := input.Credential
		credential.BindingID = ""
		err = m.vault.Save(ctx, input.Provider, credential)
	} else {
		err = m.vault.Delete(ctx, input.Provider, input.Mode)
	}
	if err != nil {
		return Receipt{}, ErrRecoveryRequired
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data.Routes[key] = routeState{Snapshot: next, Managed: true}
	record.Receipt = &receipt
	m.data.Requests[input.RequestID] = record
	if err := m.persistLocked(); err != nil {
		return Receipt{}, err
	}
	return copyReceipt(receipt), nil
}
