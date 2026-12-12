package rpc

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func RegisterAccounts(s *Server, v *View, a *service.Accounts) error {
	attach := s.methods["session/attach"]
	if v == nil || a == nil || attach == nil {
		return fmt.Errorf("accounts require the ordered view and sign-in service")
	}
	if err := a.Observe(func(reading p.AuthState) error { return PublishState(v, reading) }); err != nil {
		return err
	}
	for name, handler := range map[string]Handler{
		"auth/status": method(a.Status), "auth/login": method(a.Login),
		"auth/cancel": method(a.Cancel), "auth/logout": method(a.Logout),
	} {
		if err := s.Register(name, handler); err != nil {
			return err
		}
	}
	s.methods["session/attach"] = func(ctx context.Context, who control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
		if !who.HasGrant("auth.read") {
			return nil, threadFault(control.ErrForbidden)
		}
		return attach(ctx, who, raw)
	}
	return nil
}
