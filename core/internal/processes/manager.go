package processes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

type Manager struct {
	mu             sync.Mutex
	directory      string
	ctx            context.Context
	cancel         context.CancelFunc
	sessions       map[string]*session
	starts         map[startKey]*session
	problems       []recordlog.Problem
	quarantined    map[string]bool
	reservedStarts map[startKey]bool
	heldWorkspaces map[string]bool
	opaqueHold     bool
	cancelledRuns  map[string]bool
	endedRuns      map[string]bool
	fits           map[string]fitSize
	pool           *admission.Pool
	pending        map[startKey]*pendingStart
	creators       sync.WaitGroup
	workers        sync.WaitGroup
	closed         bool
	closeOnce      sync.Once
	closeErr       error
	ptyReaderGate  <-chan struct{}
}

func New(ctx context.Context, directory string) (_ *Manager, err error) {
	return NewWithAdmission(ctx, directory, admission.New(admission.Limits{Total: 64, PerWorkspace: 64}), nil)
}

func NewWithAdmission(ctx context.Context, directory string, pool *admission.Pool, released []recordlog.Problem) (_ *Manager, err error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		pool.Close()
		return nil, err
	}
	root, cancel := context.WithCancel(ctx)
	m := &Manager{directory: directory, ctx: root, cancel: cancel, sessions: make(map[string]*session),
		cancelledRuns: make(map[string]bool), endedRuns: make(map[string]bool), pool: pool, pending: make(map[startKey]*pendingStart),
		starts: make(map[startKey]*session), quarantined: make(map[string]bool),
		reservedStarts: make(map[startKey]bool), heldWorkspaces: make(map[string]bool)}
	ready := false
	defer func() {
		if !ready {
			err = errors.Join(err, m.Close())
		}
	}()
	releasedIDs := make(map[string]bool, len(released))
	for _, problem := range released {
		releasedIDs[problem.ID] = true
		m.quarantined[problem.ID] = true
		m.reservedStarts[startKey{problem.OwnerRunID, problem.RequestID}] = true
	}
	files, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".jsonl" || releasedIDs[strings.TrimSuffix(file.Name(), ".jsonl")] {
			continue
		}
		p, err := loadSession(filepath.Join(directory, file.Name()))
		if err != nil {
			if corruption, ok := err.(*recordlog.Corruption); ok {
				m.noteProblem(corruption.Problem)
				continue
			}
			return nil, err
		}
		if p.record.ID == "" {
			if err := errors.Join(p.file.Close(), os.Remove(filepath.Join(directory, file.Name()))); err != nil {
				return nil, err
			}
			continue
		}
		m.sessions[p.record.ID] = p
		m.starts[startKey{p.record.Owner.RunID, p.record.Request.RequestID}] = p
	}
	for _, p := range m.sessions {
		if p.record.State == Running {
			record := p.record
			record.State, record.Error = Interrupted, "core restarted; process, pending input and resize effects are not replayed"
			if err := p.appendLocked(Event{Kind: "state", Process: &record}); err != nil {
				return nil, err
			}
		}
	}
	ready = true
	return m, nil
}

func (m *Manager) Scheduling(workspace string) (admission.Snapshot, <-chan struct{}) {
	return m.pool.Snapshot(workspace)
}

func (m *Manager) find(id string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quarantined[id] {
		return nil, ErrQuarantined
	}
	p, ok := m.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	return p, nil
}

func (m *Manager) Snapshot(id string, after uint64) (View, <-chan struct{}, error) {
	p, err := m.find(id)
	if err != nil {
		return View{}, nil, err
	}
	return p.snapshot(after)
}

func (m *Manager) Status(id string) (Record, <-chan struct{}, error) {
	p, err := m.find(id)
	if err != nil {
		return Record{}, nil, err
	}
	record, changed := p.state()
	return record, changed, nil
}

func (m *Manager) EventBatch(id string, after uint64) (View, <-chan struct{}, error) {
	p, err := m.find(id)
	if err != nil {
		return View{}, nil, err
	}
	return p.batch(after)
}

func (m *Manager) List() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	records := make([]Record, 0, len(m.sessions))
	for _, p := range m.sessions {
		p.mu.Lock()
		records = append(records, p.currentRecordLocked())
		p.mu.Unlock()
	}
	sort.Slice(records, func(i, j int) bool { return records[i].CreatedAt.Before(records[j].CreatedAt) })
	return records
}

func (m *Manager) Cancel(id string) error {
	p, err := m.find(id)
	if err != nil {
		return err
	}
	if p.cancel != nil {
		p.cancel()
	}
	return nil
}

func (m *Manager) CancelRun(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancelledRuns[id] = true
	for key, pending := range m.pending {
		if key.runID == id {
			pending.cancel()
		}
	}
	for _, p := range m.sessions {
		p.mu.Lock()
		owned := p.record.Owner.RunID == id
		p.mu.Unlock()
		if owned && p.cancel != nil {
			p.cancel()
		}
	}
}

func (m *Manager) EndRun(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endedRuns[id] = true
	for _, p := range m.sessions {
		p.mu.Lock()
		owned := p.record.Owner.RunID == id && !p.record.Request.Keep
		p.mu.Unlock()
		if owned && p.cancel != nil {
			p.cancel()
		}
	}
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.cancel()
		for _, pending := range m.pending {
			pending.cancel()
		}
		m.mu.Unlock()
		m.pool.Close()
		m.creators.Wait()
		m.workers.Wait()
		for _, p := range m.sessions {
			m.closeErr = errors.Join(m.closeErr, p.file.Close())
		}
		m.closeErr = errors.Join(m.closeErr, m.pool.Drain(context.Background()))
	})
	return m.closeErr
}
