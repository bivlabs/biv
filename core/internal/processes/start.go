package processes

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/execenv"
)

type startKey struct{ runID, requestID string }

type pendingStart struct {
	record Record
	err    error
	done   chan struct{}
	cancel context.CancelFunc
}

func (m *Manager) Start(ctx context.Context, owner Owner, request Start) (Record, error) {
	return m.StartGuarded(ctx, owner, request, nil)
}

func (m *Manager) StartGuarded(ctx context.Context, owner Owner, request Start, guard func() (func(), error)) (Record, error) {
	return m.start(ctx, owner, request, guard, false)
}

func (m *Manager) start(ctx context.Context, owner Owner, request Start, guard func() (func(), error), fitted bool) (record Record, err error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if err := execenv.Validate(owner.ExecutionPath); err != nil {
		return Record{}, errors.Join(ErrInvalid, err)
	}
	owner.ExecutionPath = execenv.Clone(owner.ExecutionPath)
	if !safeID.MatchString(request.RequestID) || len(request.Argv) == 0 || request.Argv[0] == "" ||
		request.Timeout < 0 || request.Timeout > 86400 || !filepath.IsAbs(owner.Workspace) {
		return Record{}, ErrInvalid
	}
	var size int
	for _, arg := range request.Argv {
		size += len(arg)
	}
	if size > 64<<10 || len(request.Label) > 80 || strings.ContainsFunc(request.Label, unicode.IsControl) || request.PTY && !validSize(request.Cols, request.Rows) ||
		!request.PTY && (request.Cols != 0 || request.Rows != 0) {
		return Record{}, ErrInvalid
	}
	request.Argv = slices.Clone(request.Argv)
	key := startKey{owner.RunID, request.RequestID}
	m.mu.Lock()
	if m.reservedStarts[key] {
		m.mu.Unlock()
		return Record{}, ErrQuarantined
	}
	if err := m.acceptableLocked(ctx, owner.RunID, request.Keep); err != nil {
		m.mu.Unlock()
		return Record{}, err
	}
	if p := m.starts[key]; p != nil {
		r, _ := p.state()
		m.mu.Unlock()
		if !sameStart(r, owner, request) {
			return Record{}, ErrConflict
		}
		return r, nil
	}
	if pending, ok := m.pending[key]; ok {
		same := sameStart(pending.record, owner, request)
		m.mu.Unlock()
		if !same {
			return Record{}, ErrConflict
		}
		select {
		case <-ctx.Done():
			return Record{}, ctx.Err()
		case <-pending.done:
			if err := ctx.Err(); err != nil {
				return Record{}, err
			}
			return pending.record.snapshot(), pending.err
		}
	}
	if m.opaqueHold || m.heldWorkspaces[filepath.Clean(owner.Workspace)] {
		m.mu.Unlock()
		return Record{}, ErrQuarantined
	}
	executionPath := execenv.Snapshot(owner.ExecutionPath)
	if err := execenv.Validate(executionPath); err != nil {
		m.mu.Unlock()
		return Record{}, errors.Join(ErrInvalid, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	defer cancel()
	pending := &pendingStart{record: Record{Owner: owner, Request: request}, done: make(chan struct{}), cancel: cancel}
	m.pending[key] = pending
	m.creators.Add(1)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		pending.record, pending.err = record.snapshot(), err
		delete(m.pending, key)
		close(pending.done)
		m.mu.Unlock()
		m.creators.Done()
	}()

	release, err := m.pool.Acquire(ctx, admission.Owner{
		Workspace: owner.Workspace, RunID: owner.RunID, RequestID: request.RequestID, Interactive: request.PTY,
	})
	if err != nil {
		m.mu.Lock()
		stateErr := m.acceptableLocked(ctx, owner.RunID, request.Keep)
		m.mu.Unlock()
		if stateErr != nil {
			return Record{}, stateErr
		}
		if errors.Is(err, admission.ErrQueueFull) {
			return Record{}, fmt.Errorf("%w: %w", ErrConflict, err)
		}
		if errors.Is(err, admission.ErrClosed) {
			return Record{}, ErrClosed
		}
		return Record{}, err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	if guard != nil {
		unlock, err := guard()
		if err != nil {
			return Record{}, err
		}
		defer unlock()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.acceptableLocked(ctx, owner.RunID, request.Keep); err != nil {
		return Record{}, err
	}
	id := rand.Text()
	path := filepath.Join(m.directory, id+".jsonl")
	p, err := openSession(path)
	if err != nil {
		return Record{}, err
	}
	if request.Timeout == 0 {
		p.ctx, p.cancel = context.WithCancel(m.ctx)
	} else {
		p.ctx, p.cancel = context.WithTimeout(m.ctx, time.Duration(request.Timeout)*time.Second)
	}
	p.inputs, p.inputDone = make(chan Input, 16), make(chan struct{})
	if fitted {
		m.fitLocked(p, owner, request)
	}
	record = Record{ID: id, Owner: owner, Request: request, ExecutionPath: executionPath, State: Running, CreatedAt: time.Now().UTC()}
	if err := p.appendLocked(Event{Kind: "state", Process: &record}); err != nil {
		p.cancel()
		return Record{}, errors.Join(err, p.file.Close(), os.Remove(path))
	}
	m.sessions[id] = p
	m.starts[key] = p
	p.release, release = release, nil
	if err := m.launch(p); err != nil {
		p.cancel()
		return Record{}, err
	}
	record, _ = p.state()
	return record, nil
}

func (m *Manager) acceptableLocked(ctx context.Context, runID string, keep bool) error {
	if m.closed || m.ctx.Err() != nil {
		return ErrClosed
	}
	if m.cancelledRuns[runID] {
		return fmt.Errorf("%w: originating run was cancelled", ErrConflict)
	}
	if m.endedRuns[runID] && !keep {
		return fmt.Errorf("%w: originating run has ended", ErrConflict)
	}
	return ctx.Err()
}

func sameStart(record Record, owner Owner, request Start) bool {
	return record.Owner.RunID == owner.RunID && record.Owner.SessionID == owner.SessionID &&
		record.Owner.Workspace == owner.Workspace && execenv.Equal(record.Owner.ExecutionPath, owner.ExecutionPath) &&
		record.Request.Timeout == request.Timeout && record.Request.Keep == request.Keep &&
		slices.Equal(record.Request.Argv, request.Argv) && record.Request.PTY == request.PTY &&
		record.Request.Cols == request.Cols && record.Request.Rows == request.Rows
}
