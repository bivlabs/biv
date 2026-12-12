package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func queueKey(r *http.Request) core.QueueKey {
	return core.QueueKey{Workspace: r.URL.Query().Get("workspace"), SessionID: core.SessionID(r.URL.Query().Get("session_id"))}
}

func (s *Server) queueStatus(w http.ResponseWriter, r *http.Request) {
	view, _, _, err := s.Engine.Queue(queueKey(r), 0)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) changeQueue(w http.ResponseWriter, r *http.Request) {
	var input core.QueueChange
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	release := func() {}
	if input.Request != nil {
		if err := stampRequest(r, input.Request); err != nil {
			writeError(w, err)
			return
		}
		var err error
		release, err = s.admitClient(r, *input.Request, func() bool {
			_, events, _, err := s.Engine.Queue(input.QueueKey, 0)
			return err == nil && slices.ContainsFunc(events, func(event core.QueueEvent) bool {
				return event.Change != nil && event.Change.RequestID == input.RequestID
			})
		})
		if err != nil {
			writeError(w, err)
			return
		}
	}
	event, err := s.Engine.ChangeQueue(r.Context(), input)
	release()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) queueEvents(w http.ResponseWriter, r *http.Request) {
	var cursor uint64
	if raw := r.URL.Query().Get("after"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, core.ErrInvalid)
			return
		}
		cursor = value
	}
	key := queueKey(r)
	view, events, changed, err := s.Engine.Queue(key, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	controller, encoder := http.NewResponseController(w), json.NewEncoder(w)
	for {
		for _, event := range events {
			if err := encoder.Encode(event); err != nil {
				return
			}
			cursor = event.Revision
		}
		if err := controller.Flush(); err != nil || view.Problem != "" {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
		view, events, changed, err = s.Engine.Queue(key, cursor)
		if err != nil {
			return
		}
	}
}
