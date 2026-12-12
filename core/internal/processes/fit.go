package processes

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
)

type fitSize struct{ cols, rows int }

func (m *Manager) StartFitted(ctx context.Context, owner Owner, request Start) (Record, error) {
	return m.start(ctx, owner, request, nil, true)
}

func (m *Manager) Fit(ctx context.Context, sessionID string, cols, rows int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !safeID.MatchString(sessionID) || !validSize(cols, rows) {
		return ErrInvalid
	}
	size := fitSize{cols, rows}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrClosed
	}
	if kept, ok := m.fits[sessionID]; ok && kept == size {
		m.mu.Unlock()
		return nil
	}
	if m.fits == nil {
		m.fits = make(map[string]fitSize)
	}
	m.fits[sessionID] = size
	var targets []string
	for id, p := range m.sessions {
		p.mu.Lock()
		if p.fit && p.record.Owner.SessionID == sessionID && p.record.State == Running {
			targets = append(targets, id)
		}
		p.mu.Unlock()
	}
	m.mu.Unlock()
	slices.Sort(targets)
	var err error
	for _, id := range targets {
		_, resizeErr := m.Resize(ctx, id, Resize{RequestID: rand.Text(), Cols: cols, Rows: rows})
		if errors.Is(resizeErr, ErrConflict) {
			continue
		}
		err = errors.Join(err, resizeErr)
	}
	return err
}

func (m *Manager) fitLocked(p *session, owner Owner, request Start) {
	p.fit = true
	if size, ok := m.fits[owner.SessionID]; ok && request.PTY {
		p.fitCols, p.fitRows = size.cols, size.rows
	}
}

func (p *session) launchSize() (int, int) {
	if p.fitCols != 0 {
		return p.fitCols, p.fitRows
	}
	return p.record.Request.Cols, p.record.Request.Rows
}
