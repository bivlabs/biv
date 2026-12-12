package rpc

import (
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func registerResume(s *Server, threads *service.Threads) error {
	return s.Register(p.TurnResumeMethod, method(threads.Resume))
}
