package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) submitGraph(w http.ResponseWriter, r *http.Request) {
	var input core.GraphRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.SubmitGraph(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) listGraphs(w http.ResponseWriter, r *http.Request) {
	graphs, err := s.Engine.Graphs(core.RunID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, graphs)
}

func (s *Server) graphStatus(w http.ResponseWriter, r *http.Request) {
	graph, err := s.Engine.Graph(r.Context(), core.RunID(r.PathValue("id")), r.PathValue("graph"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, graph)
}

func (s *Server) cancelGraph(w http.ResponseWriter, r *http.Request) {
	graph, err := s.Engine.CancelGraph(r.Context(), core.RunID(r.PathValue("id")), r.PathValue("graph"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, graph)
}
