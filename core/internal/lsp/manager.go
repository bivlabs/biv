package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type Manager struct {
	mu        sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	sessions  map[string]*session
	requests  map[string]*startAttempt
	pool      *admission.Pool
	lifetimes sync.WaitGroup
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

func New(ctx context.Context) *Manager {
	return NewWithAdmission(ctx, admission.New(admission.Limits{
		Total: maxServers, PerWorkspace: maxServers,
	}))
}

func NewWithAdmission(ctx context.Context, pool *admission.Pool) *Manager {
	ctx, cancel := context.WithCancel(ctx)
	return &Manager{ctx: ctx, cancel: cancel, sessions: make(map[string]*session),
		requests: make(map[string]*startAttempt), pool: pool}
}

func (m *Manager) Scheduling(workspace string) (admission.Snapshot, <-chan struct{}) {
	return m.pool.Snapshot(workspace)
}

func validateStart(r StartRequest) error {
	if r.RequestID == "" || len(r.RequestID) > 128 || !utf8.ValidString(r.RequestID) ||
		r.LanguageID == "" || len(r.LanguageID) > 128 || !utf8.ValidString(r.LanguageID) ||
		!filepath.IsAbs(r.Workspace) || filepath.Clean(r.Workspace) != r.Workspace ||
		!utf8.ValidString(r.Workspace) || len(r.Argv) == 0 || r.Argv[0] == "" {
		return ErrInvalid
	}
	var options map[string]json.RawMessage
	if len(r.LanguageIDs) > 32 || len(r.Initialization) > 16<<10 ||
		len(r.Initialization) > 0 && json.Unmarshal(r.Initialization, &options) != nil {
		return ErrInvalid
	}
	for ext, id := range r.LanguageIDs {
		if !strings.HasPrefix(ext, ".") || len(ext) > 16 || id == "" || len(id) > 128 ||
			!utf8.ValidString(ext) || !utf8.ValidString(id) {
			return ErrInvalid
		}
	}
	size := len(r.Workspace)
	for _, arg := range r.Argv {
		if strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
			return ErrInvalid
		}
		size += len(arg)
	}
	if size > 64<<10 {
		return ErrLimit
	}
	return nil
}

func (m *Manager) find(id string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return nil, ErrNotFound
	}
	return s, nil
}

func (m *Manager) Snapshot(id string) (Server, error) {
	s, err := m.find(id)
	if err != nil {
		return Server{}, err
	}
	return s.snapshot(), nil
}

func (m *Manager) List() []Server {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]Server, 0, len(m.sessions))
	for _, s := range m.sessions {
		result = append(result, s.snapshot())
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func (m *Manager) forget(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return
	}
	select {
	case <-s.done:
		delete(m.sessions, id)
		delete(m.requests, s.record.Request.RequestID)
	default:
	}
}

func (m *Manager) Stop(ctx context.Context, id string) error {
	s, err := m.find(id)
	if err != nil {
		return err
	}
	return s.stop(ctx)
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		sessions := make([]*session, 0, len(m.sessions))
		for _, s := range m.sessions {
			sessions = append(sessions, s)
		}
		m.mu.Unlock()
		m.pool.Close()
		errs := make(chan error, len(sessions))
		for _, s := range sessions {
			go func() { errs <- s.stop(context.WithoutCancel(m.ctx)) }()
		}
		for range sessions {
			m.closeErr = errors.Join(m.closeErr, <-errs)
		}
		m.cancel()
		m.lifetimes.Wait()
		m.closeErr = errors.Join(m.closeErr, m.pool.Drain(context.WithoutCancel(m.ctx)))
	})
	return m.closeErr
}

func (s *session) snapshot() Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.record
	r.Request.Argv = slices.Clone(r.Request.Argv)
	r.Capabilities = slices.Clone(r.Capabilities)
	return r
}

func closeFile(f *os.File) error {
	err := f.Close()
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}
