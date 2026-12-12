package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (s *Server) modelInfo(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	info, err := s.Engine.DescribeModel(r.Context(), core.ModelQuery{
		Provider: provider.Name(values.Get("provider")), Auth: provider.AuthMode(values.Get("auth")), Model: values.Get("model")})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

type rosteredCatalog struct {
	provider.ModelCatalog
	Roster []string `json:"roster"`
}

func (s *Server) modelCatalog(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	query := core.ModelCatalogQuery{
		Provider: provider.Name(values.Get("provider")), Auth: provider.AuthMode(values.Get("auth"))}
	roster, err := s.Engine.Roster.Models(string(query.Provider))
	if err != nil {
		writeError(w, err)
		return
	}
	catalog, err := s.Engine.ModelCatalog(r.Context(), query)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rosteredCatalog{ModelCatalog: catalog, Roster: roster})
}

func (s *Server) modelRoster(w http.ResponseWriter, _ *http.Request) {
	document, err := s.Engine.Roster.Get()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, document)
}

func (s *Server) putModelRoster(w http.ResponseWriter, r *http.Request) {
	var document modelroster.Document
	if err := decodeBodyLimit(w, r, &document, 64<<10); err != nil {
		writeError(w, err)
		return
	}
	document, err := s.Engine.Roster.Put(r.Context(), document)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, document)
}

type pinnedDefault struct {
	Default *modelroster.Default `json:"default"`
}

func (s *Server) modelDefault(w http.ResponseWriter, _ *http.Request) {
	value, err := s.Engine.Roster.Default()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pinnedDefault{value})
}

func (s *Server) putModelDefault(w http.ResponseWriter, r *http.Request) {
	var value modelroster.Default
	if err := decodeBodyLimit(w, r, &value, 4<<10); err != nil {
		writeError(w, err)
		return
	}
	pinned, err := s.Engine.Roster.SetDefault(r.Context(), &value)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pinnedDefault{pinned})
}

func (s *Server) deleteModelDefault(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Engine.Roster.SetDefault(r.Context(), nil); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pinnedDefault{})
}
