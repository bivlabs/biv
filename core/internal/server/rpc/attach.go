package rpc

import (
	"context"
	"encoding/json"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func (v *View) attach(ctx context.Context, caller control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
	if !caller.OwnerScope() || !caller.HasGrant("read") {
		return nil, viewDenied()
	}
	var params p.AttachParams
	if len(raw) != 0 && json.Unmarshal(raw, &params) != nil {
		return nil, badParams("Invalid attach parameters.")
	}
	call, _ := ctx.Value(requestCallKey{}).(*requestCall)
	if call == nil || call.disconnect == nil {
		return nil, &p.Error{Code: p.CodeInternal, Message: "This connection does not support a live view."}
	}
	return v.cut(ctx, call, params)
}

func (v *View) cut(ctx context.Context, call *requestCall, params p.AttachParams) (json.RawMessage, *p.Error) {
	v.mu.Lock()
	for v.rebuilding != nil && v.err == nil {
		ready := v.rebuilding
		v.mu.Unlock()
		select {
		case <-ready:
		case <-v.done:
		case <-ctx.Done():
			return nil, viewFault(p.ErrCancelled, "Attach was cancelled.")
		}
		v.mu.Lock()
	}
	if v.err != nil {
		v.mu.Unlock()
		return nil, &p.Error{Code: p.CodeInternal, Message: "The engine view is unavailable."}
	}
	result := p.AttachResult{Mode: p.AttachSnapshot, Incarnation: v.start, Seq: v.head}
	s := &subscription{view: v, disconnect: call.disconnect, ready: make(chan struct{}, 1), retired: make(chan struct{})}
	s.presenter, s.retirePresenter = service.AttachedPresenter(ctx)
	v.ring.trim(v.now(), 0)
	if params.After != nil && params.Incarnation == v.start {
		if missed, ok := v.ring.after(*params.After, v.head); ok {
			s.replay = missed
			result.Mode = p.AttachReplay
			result.From = *params.After
		}
	}
	if result.Mode == p.AttachSnapshot {
		result.Snapshot = v.snapshotLocked()
	}
	if !call.offer(s) {
		v.mu.Unlock()
		return nil, viewFault(p.ErrCancelled, "Attach was cancelled.")
	}
	v.screens[s] = struct{}{}
	if len(s.replay) > 0 {
		s.signal()
	}
	v.mu.Unlock()

	var payload any = result
	if result.Mode == p.AttachReplay {
		payload = struct {
			p.AttachResult
			From uint64 `json:"from"`
		}{result, result.From}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		s.detach()
		return nil, &p.Error{Code: p.CodeInternal, Message: "The engine view could not be encoded."}
	}
	if _, err := p.Encode(p.Message{ID: call.id, Result: data}); err != nil {
		s.detach()
		return nil, viewFault(p.ErrTooLarge, "This view is too large to send in one snapshot.")
	}
	if ctx.Err() != nil {
		s.detach()
		return nil, viewFault(p.ErrCancelled, "Attach was cancelled.")
	}
	return data, nil
}

type subscription struct {
	presenter       *service.PreviewPresenter
	retirePresenter context.CancelFunc
	installed       bool
	view            *View
	disconnect      context.CancelFunc
	ready           chan struct{}
	retired         chan struct{}
	replay          []viewFrame
	live            frameQueue
	closed          bool
}

func (s *subscription) wake() <-chan struct{} {
	s.view.mu.Lock()
	s.installed = true
	s.view.mu.Unlock()
	return s.ready
}

func (s *subscription) signal() {
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

func (s *subscription) next() ([]byte, bool) {
	select {
	case <-s.retired:
		return nil, false
	default:
	}
	var f viewFrame
	if len(s.replay) > 0 {
		f = s.replay[0]
		s.replay[0] = viewFrame{}
		s.replay = s.replay[1:]
	} else {
		pending := s.live.take()
		if pending == nil {
			return nil, false
		}
		var err error
		if f, err = pending.materialize(); err != nil {
			s.disconnect()
			return nil, false
		}
	}
	if count, _ := s.live.size(); len(s.replay) > 0 || count > 0 {
		s.signal()
	}
	return f.line, true
}
func (s *subscription) detach() {
	v := s.view
	v.mu.Lock()
	defer v.mu.Unlock()
	s.discardLocked()
}
func (s *subscription) discardLocked() {
	if !s.closed {
		if s.retirePresenter != nil {
			s.retirePresenter()
		}
		delete(s.view.screens, s)
		s.closed = true
		close(s.retired)
	}
}
func (s *subscription) closeLocked() { s.discardLocked(); s.disconnect() }
