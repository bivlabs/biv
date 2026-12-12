package authflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

const lifetime = 10 * time.Minute

type Manager struct {
	PageLanguage func(context.Context) (string, error)
	mu           sync.Mutex
	access       *access.Manager
	backends     map[provider.Name]provider.Backend
	redirects    map[provider.Name]string
	store        metadataStore
	transactions map[string]*transaction
	changed      chan struct{}
	ctx          context.Context
	cancel       context.CancelFunc
	workers      sync.WaitGroup
	closed       bool
	failed       bool
	closeOnce    sync.Once
	closeErr     error
	openURL      func(context.Context, string) error
}

func openManager(ctx context.Context, config Config, s metadataStore) (*Manager, error) {
	data, err := s.load()
	if err != nil {
		_ = s.close()
		return nil, err
	}
	runtimeCtx, cancel := context.WithCancel(context.Background())
	m := &Manager{access: config.Access, backends: maps.Clone(config.Backends),
		redirects: maps.Clone(config.Redirects), store: s, transactions: make(map[string]*transaction),
		ctx: runtimeCtx, cancel: cancel, openURL: config.OpenURL}
	for id, r := range data.Records {
		if code, ok := strings.CutPrefix(r.Info.SanitizedError, "authorization_error:"); ok {
			r.Info.SanitizedError = authorizationReason(code)
			r.Events[len(r.Events)-1].Info.SanitizedError = r.Info.SanitizedError
		}
		t := &transaction{record: r, changed: make(chan struct{})}
		m.transactions[id] = t
		if !r.Info.State.Terminal() || r.Info.State == Interrupted {
			receipt, found, lookupErr := m.access.LookupChange(ctx, changeID(id))
			if found && lookupErr == nil && matchesReceipt(r, receipt) {
				t.record.Info.Result = &receipt
				appendTransition(t, Completed, "")
			} else if r.Info.State != Interrupted {
				reason := "unconfirmed"
				if lookupErr != nil || found {
					reason = "recovery_required"
				}
				appendTransition(t, Interrupted, reason)
			}
		}
	}
	if err := m.persistLocked(); err != nil {
		cancel()
		_ = s.close()
		return nil, err
	}
	return m, nil
}

func changeID(id string) string { return "login_" + id }

func matchesReceipt(r record, receipt access.Receipt) bool {
	return receipt.RequestID == changeID(r.Info.LoginID) && receipt.Operation == access.Set &&
		receipt.Snapshot.Provider == r.Request.Provider && receipt.Snapshot.Mode == provider.OAuth &&
		receipt.Snapshot.Configured && receipt.Snapshot.Revision > 0 &&
		validID(receipt.Snapshot.BindingID) && receipt.Snapshot.AuthState == access.Unverified &&
		receipt.Snapshot.ActiveUses == 0 && receipt.Snapshot.LastVerifiedAt == nil &&
		(receipt.Snapshot.ExpiresAt == nil || !receipt.Snapshot.ExpiresAt.IsZero()) &&
		receipt.Snapshot.Revision-1 == r.Request.ExpectedAuthRevision &&
		receipt.ProviderRevocation == "not_performed"
}

func validIdentity(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func randomID() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (m *Manager) Start(ctx context.Context, actualClientID string, input StartRequest) (Info, error) {
	return m.startWithBrowser(ctx, actualClientID, input, false)
}

func (m *Manager) StartCurrent(ctx context.Context, clientID, key string) (Info, error) {
	return m.startWithBrowser(ctx, clientID, StartRequest{Provider: provider.OpenAI, RequestID: key, OpenBrowser: true}, true)
}

func (m *Manager) startWithBrowser(ctx context.Context, actualClientID string, input StartRequest, current bool) (Info, error) {
	open := input.OpenBrowser
	input.OpenBrowser = false
	info, err := m.start(ctx, actualClientID, input, current)
	if err != nil || !open || info.State != AwaitingAuthorization {
		return info, err
	}
	m.mu.Lock()
	t := m.transactions[info.LoginID]
	first := t != nil && !t.browserTried
	if first {
		t.browserTried = true
	}
	m.mu.Unlock()
	if !first {
		return info, nil
	}
	info.Browser = BrowserFailed
	if m.openURL != nil && strings.HasPrefix(info.AuthorizationURL, "https://") {
		openCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if m.openURL(openCtx, info.AuthorizationURL) == nil {
			info.Browser = BrowserOpened
		}
	}
	return info, nil
}

func (m *Manager) start(ctx context.Context, actualClientID string, input StartRequest, current bool) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if !validIdentity(actualClientID) || !validIdentity(input.RequestID) ||
		(input.ClientID != "" && input.ClientID != actualClientID) {
		return Info{}, ErrInvalid
	}
	input.ClientID = actualClientID
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usableLocked(); err != nil {
		return Info{}, err
	}
	for _, t := range m.transactions {
		if t.record.ClientID == actualClientID && t.record.Request.RequestID == input.RequestID {
			if current {
				input.ExpectedAuthRevision = t.record.Request.ExpectedAuthRevision
			}
			if t.record.Request != input {
				return Info{}, ErrConflict
			}
			return publicInfo(t), nil
		}
	}
	backend := m.backends[input.Provider]
	redirect := m.redirects[input.Provider]
	if (input.Provider != provider.OpenAI && input.Provider != provider.Anthropic) ||
		backend == nil || redirect == "" {
		return Info{}, ErrUnsupported
	}
	for _, t := range m.transactions {
		if t.record.Request.Provider == input.Provider && !t.record.Info.State.Terminal() {
			return Info{}, ErrActive
		}
	}
	if len(m.transactions) >= maxRecords {
		return Info{}, ErrFull
	}
	status, err := m.access.Status(ctx, input.Provider, provider.OAuth)
	if err != nil {
		return Info{}, ErrRecovery
	}
	if status.AuthState == access.RecoveryRequired {
		return Info{}, access.ErrRecoveryRequired
	}
	if current {
		input.ExpectedAuthRevision = status.Revision
	} else if status.Revision != input.ExpectedAuthRevision {
		return Info{}, access.ErrRevisionConflict
	}
	if status.ActiveUses != 0 {
		return Info{}, &access.InUseError{Count: status.ActiveUses}
	}
	id := randomID()
	t := &transaction{record: record{ClientID: actualClientID, Request: input,
		Info: Info{LoginID: id, Provider: input.Provider, ExpiresAt: time.Now().UTC().Add(lifetime)}},
		changed: make(chan struct{})}
	t.ctx, t.cancel = context.WithDeadline(m.ctx, t.record.Info.ExpiresAt)
	m.transactions[id] = t
	appendTransition(t, Queued, "")
	if err := m.persistLocked(); err != nil {
		t.cancel()
		return Info{}, err
	}
	if err := m.beginLocked(t, backend, redirect); err != nil {
		if m.failed {
			return Info{}, ErrRecovery
		}
		reason := "unsupported_provider_flow"
		if errors.Is(err, ErrCallbackUnavailable) {
			reason = "callback_unavailable"
		}
		if saveErr := m.transitionLocked(t, Failed, reason); saveErr != nil {
			return Info{}, saveErr
		}
		t.cancel()
	}
	return publicInfo(t), nil
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		m.mu.Unlock()
		m.workers.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.closeErr = m.store.close()
		if m.failed {
			m.closeErr = errors.Join(ErrRecovery, m.closeErr)
		}
	})
	return m.closeErr
}
