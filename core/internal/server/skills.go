package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/bivlabs/biv/core/internal/skills"
)

const SkillsCatalogFeature = "runtime.skills-catalog.v1"
const SkillSelectionFeature = "runtime.skill-selection.v1"

const SkillsPackFeature = "runtime.skills-pack.v1"

const FolderSkillConsentFeature = "runtime.folder-skill-consent.v1"

type skillPacks struct {
	Packs []string `json:"packs"`
}

func (s *Server) listSkillPacks(w http.ResponseWriter, r *http.Request) {
	packs, err := s.Engine.Skills.PackRoots()
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, skillPacks{packs})
}

func (s *Server) changeSkillPacks(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Action string `json:"action"`
		Path   string `json:"path"`
	}
	if err := decodeBodyLimit(w, r, &request, 8<<10); err != nil {
		writeError(w, err)
		return
	}
	var packs []string
	var err error
	switch request.Action {
	case "add":
		packs, err = s.Engine.Skills.AddPackRoot(r.Context(), request.Path)
	case "remove":
		packs, err = s.Engine.Skills.RemovePackRoot(r.Context(), request.Path)
	default:
		err = skills.ErrInvalid
	}
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, skillPacks{packs})
}

func (s *Server) folderSkills(w http.ResponseWriter, r *http.Request) {
	status, err := s.Engine.Skills.FolderSkills(r.Context(), r.URL.Query().Get("workspace"))
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) decideFolderSkills(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Workspace string `json:"workspace"`
		Decision  string `json:"decision"`
	}
	if err := decodeBodyLimit(w, r, &request, 8<<10); err != nil {
		writeError(w, err)
		return
	}
	status, err := s.Engine.Skills.DecideFolderSkills(r.Context(), request.Workspace, request.Decision)
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) listSkills(w http.ResponseWriter, r *http.Request) {
	entries, err := s.Engine.Skills.List(r.Context(), r.URL.Query().Get("workspace"), r.URL.Query().Get("scope"))
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) getSkill(w http.ResponseWriter, r *http.Request) {
	document, err := s.Engine.Skills.Get(r.Context(), r.URL.Query().Get("workspace"), r.PathValue("scope"), r.PathValue("id"))
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, document)
}

func (s *Server) checkSkills(w http.ResponseWriter, r *http.Request) {
	var selected []skills.Ref
	if raw, exists := r.URL.Query()["selected"]; exists {
		if len(raw) != 1 || len(raw[0]) > 4096 {
			writeError(w, skills.ErrInvalid)
			return
		}
		decoder := json.NewDecoder(strings.NewReader(raw[0]))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&selected) != nil || selected == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
			writeError(w, skills.ErrInvalid)
			return
		}
	}
	report, err := s.Engine.Skills.Check(r.Context(), r.URL.Query().Get("workspace"), r.URL.Query().Get("scope"), selected)
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) reloadSkills(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Workspace        string        `json:"workspace"`
		RequestID        string        `json:"request_id"`
		ExpectedRevision *uint64       `json:"expected_revision"`
		ApprovedRoots    []skills.Root `json:"approved_roots"`
	}
	if err := decodeBodyLimit(w, r, &request, 64<<10); err != nil {
		writeError(w, err)
		return
	}
	if request.ExpectedRevision == nil {
		writeError(w, skills.ErrInvalid)
		return
	}
	receipt, err := s.Engine.Skills.Reload(r.Context(), skills.ReloadRequest{Workspace: request.Workspace,
		RequestID: request.RequestID, ExpectedRevision: *request.ExpectedRevision, ApprovedRoots: request.ApprovedRoots})
	if err != nil {
		writeSkillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func writeSkillError(w http.ResponseWriter, err error) {
	if errors.Is(err, skills.ErrConfiguration) {
		writeJSON(w, http.StatusServiceUnavailable, struct {
			Error string `json:"error"`
		}{err.Error()})
		return
	}
	writeError(w, err)
}
