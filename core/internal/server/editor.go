package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
)

func (s *Server) listEditors(w http.ResponseWriter, r *http.Request) {
	editors, err := s.Engine.Editors(drafts.Key{Workspace: r.URL.Query().Get("workspace"), SessionID: r.URL.Query().Get("session_id")})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, editors)
}

func (s *Server) startEditor(w http.ResponseWriter, r *http.Request) {
	var request core.EditorRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	editor, err := s.Engine.StartEditor(r.Context(), request)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, editor)
}

func (s *Server) editorStatus(w http.ResponseWriter, r *http.Request) {
	editor, err := s.Engine.Editor(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, editor)
}

func (s *Server) finishEditor(w http.ResponseWriter, r *http.Request) {
	var request core.EditorFinish
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.FinishEditor(r.Context(), r.PathValue("id"), request)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) discardEditor(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.DiscardEditor(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}
