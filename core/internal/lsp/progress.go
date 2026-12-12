package lsp

import (
	"context"
	"encoding/json"
	"time"
)

const settleMax = 10 * time.Second

func (s *session) progress(msg wireMessage) {
	var params struct {
		Token json.RawMessage `json:"token"`
		Value struct {
			Kind string `json:"kind"`
		} `json:"value"`
		Quiescent *bool `json:"quiescent"`
	}
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case msg.Method == "$/progress" && params.Value.Kind == "begin":
		s.work[string(params.Token)] = true
	case msg.Method == "$/progress" && params.Value.Kind == "end":
		delete(s.work, string(params.Token))
	case msg.Method == "experimental/serverStatus" && params.Quiescent != nil:
		s.statusReported, s.quiescent = true, *params.Quiescent
	default:
		return
	}
	if !s.busy() {
		s.waitedOut = false
	}
	close(s.workChanged)
	s.workChanged = make(chan struct{})
}

func (s *session) busy() bool {
	return len(s.work) > 0 || s.statusReported && !s.quiescent ||
		s.record.Request.ServerStatus && !s.statusReported
}

func (s *session) waitSettled(ctx context.Context, limit time.Duration) bool {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		busy, waitedOut, changed := s.busy(), s.waitedOut, s.workChanged
		s.mu.Unlock()
		if !busy {
			return true
		}
		if waitedOut {
			return false
		}
		select {
		case <-changed:
		case <-deadline.C:
			s.mu.Lock()
			s.waitedOut = true
			s.mu.Unlock()
			return false
		case <-ctx.Done():
			return false
		case <-s.ctx.Done():
			return false
		}
	}
}
