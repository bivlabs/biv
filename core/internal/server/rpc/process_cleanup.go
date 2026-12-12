package rpc

import "github.com/bivlabs/biv/core/internal/service"

func RegisterProcessCleanup(s *Server, ops service.ProcessCleanup) error {
	return s.Register("process/cleanup", method(ops.Cleanup))
}
