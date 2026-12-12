package rpc

import (
	"errors"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/service"
)

func RegisterComputer(s *Server, v *View, ctl *desktop.Controller, dataDir string) error {
	if v == nil || ctl == nil || dataDir == "" {
		return errors.New("computer requires a view and a profile controller")
	}
	ops := &service.Computer{Controller: ctl}
	if err := s.Register("computer/status", method(ops.Status)); err != nil {
		return err
	}
	if err := s.Register("computer/pause", method(ops.Pause)); err != nil {
		return err
	}
	return ctl.Observe(dataDir, func(state desktop.State) error {
		return PublishState(v, service.ComputerReading(state))
	})
}
