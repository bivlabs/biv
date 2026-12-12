package access

import (
	"context"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

type Vault interface {
	Load(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error)
	Save(context.Context, provider.Name, provider.Credential) error
	Delete(context.Context, provider.Name, provider.AuthMode) error
	Configured(provider.Name, provider.AuthMode) (bool, error)
}

type Manager struct {
	vault       Vault
	backends    map[provider.Name]provider.Backend
	routes      map[credentialRoute]credentialLock
	mutations   credentialLock
	mu          sync.Mutex
	changed     chan struct{}
	data        controlData
	store       metadataStore
	fingerprint func(ChangeInput) (string, error)
	active      map[string]int
	flights     map[credentialRoute]*refreshFlight
	ctx         context.Context
	cancel      context.CancelFunc
	workers     sync.WaitGroup
	closed      bool
	failed      bool
	closeOnce   sync.Once
	closeErr    error
}

func New(vault Vault, backends map[provider.Name]provider.Backend) *Manager {
	return newManager(vault, backends, signingKey(randomID()).fingerprint)
}

func newManager(vault Vault, backends map[provider.Name]provider.Backend, fingerprint func(ChangeInput) (string, error)) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{vault: vault, backends: maps.Clone(backends),
		routes: make(map[credentialRoute]credentialLock), mutations: newCredentialLock(),
		fingerprint: fingerprint,
		data:        controlData{Routes: make(map[string]routeState), Requests: make(map[string]requestRecord)},
		active:      make(map[string]int), flights: make(map[credentialRoute]*refreshFlight), ctx: ctx, cancel: cancel}
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.OAuth, provider.APIKey} {
			m.routes[credentialRoute{name, mode}] = newCredentialLock()
		}
	}
	return m
}

func (m *Manager) Get(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	unlock, err := m.lockRoute(ctx, name, mode)
	if err != nil {
		return provider.Credential{}, err
	}
	if err := m.ensureRoute(name, mode); err != nil {
		unlock()
		return provider.Credential{}, err
	}
	m.mu.Lock()
	err = m.usableLocked(name, mode)
	s := m.snapshotLocked(name, mode)
	m.mu.Unlock()
	if err != nil {
		unlock()
		return provider.Credential{}, err
	}
	if !s.Configured {
		unlock()
		return provider.Credential{}, provider.ErrCredentials
	}
	if s.AuthState == ReauthRequired {
		unlock()
		return provider.Credential{}, provider.ErrAuthentication
	}
	credential, err := m.vault.Load(ctx, name, mode)
	if err != nil {
		unlock()
		return provider.Credential{}, err
	}
	if credential.Mode != mode {
		unlock()
		return provider.Credential{}, provider.ErrAuthentication
	}
	credential.BindingID = s.BindingID
	if mode == provider.OAuth && !credential.ExpiresAt.IsZero() &&
		time.Until(credential.ExpiresAt) <= 30*time.Second {
		flight, err := m.startRefresh(name, credential)
		unlock()
		if err != nil {
			return provider.Credential{}, err
		}
		return waitRefresh(ctx, flight)
	}
	unlock()
	return credential, nil
}

func (m *Manager) Refresh(ctx context.Context, name provider.Name, previous provider.Credential) (provider.Credential, error) {
	unlock, err := m.lockRoute(ctx, name, provider.OAuth)
	if err != nil {
		return provider.Credential{}, err
	}
	if err := m.ensureRoute(name, provider.OAuth); err != nil {
		unlock()
		return provider.Credential{}, err
	}
	m.mu.Lock()
	err = m.usableLocked(name, provider.OAuth)
	state := m.data.Routes[routeKey(name, provider.OAuth)]
	m.mu.Unlock()
	if err != nil {
		unlock()
		return provider.Credential{}, err
	}
	empty := previous == (provider.Credential{})
	if !empty && (previous.Mode != provider.OAuth ||
		(previous.BindingID != "" && previous.BindingID != state.Snapshot.BindingID) ||
		(previous.BindingID == "" && (m.store != nil || state.Managed))) {
		unlock()
		return provider.Credential{}, ErrBindingMismatch
	}
	if !state.Snapshot.Configured {
		unlock()
		return provider.Credential{}, provider.ErrCredentials
	}
	current, err := m.vault.Load(ctx, name, provider.OAuth)
	if err != nil {
		unlock()
		return provider.Credential{}, err
	}
	if current.Mode != provider.OAuth || previous.Mode != "" && previous.Mode != provider.OAuth {
		unlock()
		return provider.Credential{}, provider.ErrAuthentication
	}
	current.BindingID = state.Snapshot.BindingID
	if previous.AccessToken != "" && previous.AccessToken != current.AccessToken {
		unlock()
		return current, nil
	}
	flight, err := m.startRefresh(name, current)
	unlock()
	if err != nil {
		return provider.Credential{}, err
	}
	return waitRefresh(ctx, flight)
}

func (m *Manager) Save(ctx context.Context, name provider.Name, credential provider.Credential) error {
	if !validateCredential(credential) {
		return provider.ErrInvalidInput
	}
	unlock, err := m.lockRoute(ctx, name, credential.Mode)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.ensureRoute(name, credential.Mode); err != nil {
		return err
	}
	m.mu.Lock()
	revision := m.data.Routes[routeKey(name, credential.Mode)].Snapshot.Revision
	m.mu.Unlock()
	_, err = m.changeLocked(ctx, ChangeInput{RequestID: randomID(), Provider: name, Mode: credential.Mode,
		ExpectedRevision: revision, Operation: Set, Credential: credential})
	return err
}

func (m *Manager) Delete(ctx context.Context, name provider.Name, mode provider.AuthMode) error {
	unlock, err := m.lockRoute(ctx, name, mode)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.ensureRoute(name, mode); err != nil {
		return err
	}
	m.mu.Lock()
	revision := m.data.Routes[routeKey(name, mode)].Snapshot.Revision
	m.mu.Unlock()
	_, err = m.changeLocked(ctx, ChangeInput{RequestID: randomID(), Provider: name, Mode: mode,
		ExpectedRevision: revision, Operation: Delete})
	return err
}

func (m *Manager) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	if _, ok := m.routes[credentialRoute{name, mode}]; !ok {
		return false, provider.ErrInvalidInput
	}
	return m.vault.Configured(name, mode)
}

const NotSignedIn = "not_signed_in"

func (m *Manager) Availability(name provider.Name, mode provider.AuthMode) string {
	if _, ok := m.routes[credentialRoute{name, mode}]; !ok {
		return ""
	}
	present, err := m.vault.Configured(name, mode)
	m.mu.Lock()
	defer m.mu.Unlock()
	_, recorded := m.data.Routes[routeKey(name, mode)]
	s := m.snapshotLocked(name, mode)
	switch {
	case err != nil || s.AuthState == RecoveryRequired || recorded && present != s.Configured:
		return RecoveryRequired
	case !present:
		return NotSignedIn
	case s.AuthState == ReauthRequired:
		return ReauthRequired
	}
	return ""
}

func EnvironmentKey(name provider.Name) (string, error) {
	var variable string
	switch name {
	case provider.OpenAI:
		variable = "OPENAI_API_KEY"
	case provider.Anthropic:
		variable = "ANTHROPIC_API_KEY"
	default:
		return "", provider.ErrInvalidInput
	}
	value := strings.TrimSpace(os.Getenv(variable))
	if value == "" {
		return "", fmt.Errorf("%w: %s is empty", provider.ErrCredentials, variable)
	}
	return value, nil
}
