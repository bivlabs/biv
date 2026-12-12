package processes

import (
	"context"
	"errors"
	"fmt"
)

func validSize(cols, rows int) bool {
	return cols >= 1 && cols <= 500 && rows >= 1 && rows <= 200
}

func (m *Manager) Resize(ctx context.Context, id string, request Resize) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if !safeID.MatchString(request.RequestID) || !validSize(request.Cols, request.Rows) {
		return Receipt{}, ErrInvalid
	}
	p, err := m.find(id)
	if err != nil {
		return Receipt{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.record.Request.PTY {
		return Receipt{}, fmt.Errorf("%w: resize requires a PTY", ErrInvalid)
	}
	var receipt Receipt
	for _, sequence := range p.index.resizes[request.RequestID] {
		event, err := p.eventLocked(sequence)
		if err != nil {
			return Receipt{}, err
		}
		if event.Resize == nil || event.Resize.RequestID != request.RequestID {
			return Receipt{}, ErrInvalid
		}
		if *event.Resize != request {
			return Receipt{}, ErrConflict
		}
		switch event.Kind {
		case "resize_queued":
			receipt = Receipt{id, request.RequestID, event.Sequence}
		case "resized":
			return receipt, nil
		case "resize_failed":
			return receipt, fmt.Errorf("%w: %s", ErrConflict, event.Error)
		}
	}
	if receipt.Sequence != 0 {
		return receipt, fmt.Errorf("%w: resize outcome is unknown; it will not be replayed", ErrConflict)
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if p.record.State != Running || p.ctx.Err() != nil || p.terminal == nil {
		return Receipt{}, fmt.Errorf("%w: resize requires a live PTY", ErrConflict)
	}
	if err := p.appendLocked(Event{Kind: "resize_queued", Resize: &request}); err != nil {
		return Receipt{}, err
	}
	receipt = Receipt{id, request.RequestID, p.record.Sequence}
	if err := resizePTY(p.terminal, request.Cols, request.Rows); err != nil {
		persistErr := p.appendLocked(Event{Kind: "resize_failed", Resize: &request, Error: err.Error()})
		return receipt, errors.Join(err, persistErr)
	}
	record := p.record
	record.Cols, record.Rows = request.Cols, request.Rows
	if err := p.appendLocked(Event{Kind: "resized", Resize: &request, Process: &record}); err != nil {
		return receipt, err
	}
	return receipt, nil
}
