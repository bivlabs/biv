package rpc

import (
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func RegisterProcessFit(s *Server, ops service.ProcessFit) error {
	return s.Register(p.ProcessFitMethod, method(ops.Fit))
}
