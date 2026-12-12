package lsp

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type startAttempt struct {
	request StartRequest
	session *session
	ready   chan struct{}
	err     error
}

func (m *Manager) Start(ctx context.Context, request StartRequest) (Server, error) {
	ctx, cancel := context.WithTimeout(ctx, initializeMax)
	defer cancel()
	if err := validateStart(request); err != nil {
		return Server{}, err
	}
	request.Argv = slices.Clone(request.Argv)
	request.LanguageIDs = maps.Clone(request.LanguageIDs)
	request.Initialization = slices.Clone(request.Initialization)
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return Server{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return Server{}, err
	}
	if existing := m.requests[request.RequestID]; existing != nil {
		old := existing.request
		if old.Workspace != request.Workspace || old.LanguageID != request.LanguageID ||
			old.ServerStatus != request.ServerStatus ||
			!slices.Equal(old.Argv, request.Argv) || !maps.Equal(old.LanguageIDs, request.LanguageIDs) ||
			!bytes.Equal(old.Initialization, request.Initialization) {
			m.mu.Unlock()
			return Server{}, ErrConflict
		}
		select {
		case <-existing.ready:
			s := existing.session
			m.mu.Unlock()
			return s.snapshot(), nil
		default:
		}
		m.mu.Unlock()
		return m.awaitStart(ctx, existing)
	}
	a := &startAttempt{request: request, ready: make(chan struct{})}
	m.requests[request.RequestID] = a
	m.lifetimes.Add(1)
	m.mu.Unlock()

	acquireCtx, acquireCancel := context.WithCancel(ctx)
	stop := context.AfterFunc(m.ctx, acquireCancel)
	release, err := m.pool.Acquire(acquireCtx, admission.Owner{
		Workspace: request.Workspace, RequestID: request.RequestID,
	})
	stop()
	acquireCancel()
	if err != nil {
		switch {
		case errors.Is(err, admission.ErrClosed):
			err = ErrClosed
		case errors.Is(err, admission.ErrQueueFull):
			err = fmt.Errorf("%w: %w", ErrLimit, err)
		}
		m.rejectStart(a, err)
		return Server{}, err
	}

	m.mu.Lock()
	switch {
	case m.closed || m.ctx.Err() != nil:
		err = ErrClosed
	case ctx.Err() != nil:
		err = ctx.Err()
	}
	if err != nil {
		m.mu.Unlock()
		release()
		m.rejectStart(a, err)
		return Server{}, err
	}
	s := newSession(m.ctx, Server{ID: rand.Text(), Request: request, State: "starting",
		PositionEncoding: "utf-16", Capabilities: []byte("null")})
	s.release = release
	a.session = s
	m.sessions[s.record.ID] = s
	m.mu.Unlock()
	go m.run(a)
	return m.awaitStart(ctx, a)
}

func (m *Manager) rejectStart(a *startAttempt, err error) {
	m.mu.Lock()
	delete(m.requests, a.request.RequestID)
	a.err = err
	close(a.ready)
	m.mu.Unlock()
	m.lifetimes.Done()
}

func (m *Manager) awaitStart(ctx context.Context, a *startAttempt) (Server, error) {
	var err error
	select {
	case <-a.ready:
		err = a.err
	case <-ctx.Done():
		err = ctx.Err()
	}
	m.mu.Lock()
	s := a.session
	m.mu.Unlock()
	if s == nil {
		return Server{}, err
	}
	return s.snapshot(), err
}

func (m *Manager) run(a *startAttempt) {
	defer m.lifetimes.Done()
	s := a.session
	err := s.launch()
	if err != nil {
		s.fail(err)
		s.mu.Lock()
		if s.stopping && s.record.State != "failed" {
			s.record.State = "stopped"
		}
		s.mu.Unlock()
		close(s.ready)
		s.release()
		close(s.done)
	} else {
		ctx, cancel := context.WithTimeout(s.ctx, initializeMax)
		err = s.initialize(ctx)
		cancel()
		if err != nil {
			s.fail(err)
		} else {
			s.recordWorkspace()
		}
		close(s.ready)
		if err != nil {
			<-s.done
		}
	}
	a.err = err
	close(a.ready)
	<-s.done
}
