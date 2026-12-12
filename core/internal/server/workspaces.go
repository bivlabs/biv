package server

import "net/http"

func (s *Server) inspectWorkspace(w http.ResponseWriter, r *http.Request) {
	observation, err := s.Engine.InspectWorkspace(r.Context(), r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, observation)
}
