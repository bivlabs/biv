package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
)

func (s *Server) startProcess(w http.ResponseWriter, r *http.Request) {
	var request processes.Start
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	if request.Label != "" {
		writeError(w, fmt.Errorf("%w: json: unknown field \"label\"", core.ErrInvalid))
		return
	}
	record, err := s.Engine.StartProcess(r.Context(), core.RunID(r.PathValue("id")), request)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, record)
}

func (s *Server) processStatus(w http.ResponseWriter, r *http.Request) {
	record, _, err := s.Engine.Processes.Status(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, record)
}

func (s *Server) processInput(w http.ResponseWriter, r *http.Request) {
	var input processes.Input
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.Processes.Write(r.Context(), r.PathValue("id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, receipt)
}

func (s *Server) cancelProcess(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.Processes.Cancel(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Requested bool `json:"cancel_requested"`
	}{true})
}

func (s *Server) resizeProcess(w http.ResponseWriter, r *http.Request) {
	var request processes.Resize
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.Processes.Resize(r.Context(), r.PathValue("id"), request)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, receipt)
}

func (s *Server) processEvents(w http.ResponseWriter, r *http.Request) {
	var cursor uint64
	if raw := r.URL.Query().Get("after"); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeError(w, processes.ErrInvalid)
			return
		}
		cursor = value
	}
	id := r.PathValue("id")
	view, changed, err := s.Engine.Processes.EventBatch(id, cursor)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	for {
		for _, event := range view.Events {
			if err := encoder.Encode(event); err != nil {
				return
			}
			cursor = event.Sequence
		}
		if err := controller.Flush(); err != nil {
			return
		}
		if cursor >= view.Process.Sequence {
			if view.Process.State != processes.Running {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-changed:
			}
		} else if r.Context().Err() != nil {
			return
		}
		view, changed, err = s.Engine.Processes.EventBatch(id, cursor)
		if err != nil {
			return
		}
	}
}
