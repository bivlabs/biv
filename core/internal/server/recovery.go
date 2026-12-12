package server

import (
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

const RecoveryFeature = "runtime.recovery.v1"

const RecoveryReleaseFeature = "runtime.recovery-release.v1"

type RecoveryReport struct {
	Problems []recordlog.Problem   `json:"problems"`
	Released []core.ReleasedRecord `json:"released"`
}

func (s *Server) recovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, RecoveryReport{Problems: s.Engine.Recovery(), Released: s.Engine.Releases()})
}

func (s *Server) workspaceHolds(w http.ResponseWriter, r *http.Request) {
	workspace := r.URL.Query().Get("workspace")
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		writeError(w, fmt.Errorf("%w: holds need one canonical absolute workspace", core.ErrInvalid))
		return
	}
	p := authority(r).principal
	holds := s.Engine.WorkspaceHolds(workspace)
	for i := range holds.Holds {
		hold := &holds.Holds[i]
		hold.Releasable = ownerClient(p) && workspaceAllowed(p, hold.Workspace)
	}
	writeJSON(w, http.StatusOK, holds)
}

func (s *Server) releaseRecovery(w http.ResponseWriter, r *http.Request) {
	var input core.RecoveryReleaseRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	result, err := s.Engine.ReleaseRecovery(input, callerClient(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
