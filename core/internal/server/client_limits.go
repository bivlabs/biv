package server

import (
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/access"
)

func callerClient(r *http.Request) string {
	return access.Caller(authority(r).principal)
}

func stampClient(r *http.Request, id *string) error {
	return access.StampClient(authority(r).principal, id)
}

func stampRequest(r *http.Request, request *core.Request) error {
	if request.Loop != (core.LoopRequest{}) {
		return fmt.Errorf("%w: unknown field %q", core.ErrInvalid, "loop")
	}
	return access.StampRequest(authority(r).principal, request)
}

func (s *Server) admitClient(r *http.Request, request core.Request, retried func() bool) (func(), error) {
	return service.AdmitClient(s.Engine, authority(r).principal, request, retried)
}
