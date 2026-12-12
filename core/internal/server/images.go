package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/images"
)

func (s *Server) putImage(w http.ResponseWriter, r *http.Request) {
	var upload struct {
		Name string `json:"name"`
		Data []byte `json:"data"`
	}
	limit := int64(4*((images.MaxBytes+2)/3) + 4096)
	if err := decodeBodyLimit(w, r, &upload, limit); err != nil {
		writeError(w, err)
		return
	}
	workspace := r.URL.Query().Get("workspace")
	var ref images.Ref
	var err error
	if workspace == "" {
		ref, err = s.Engine.Images.Put(r.Context(), upload.Name, upload.Data)
	} else {
		ref, err = s.Engine.Images.PutScoped(r.Context(), workspace, upload.Name, upload.Data)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ref)
}

func (s *Server) getImage(w http.ResponseWriter, r *http.Request) {
	ref, data, err := s.Engine.Images.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Image images.Ref `json:"image"`
		Data  []byte     `json:"data"`
	}{ref, data})
}
