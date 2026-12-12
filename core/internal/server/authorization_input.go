package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service/access"
)

func authorizeBody(r *http.Request, input any) error {
	a := authority(r)
	return a.server.checks().Input(r.Context(), a.principal, r.PathValue("id"), permission(r.Pattern).target == "body", input)
}

func ownerClient(p control.Principal) bool { return access.OwnerClient(p) }
