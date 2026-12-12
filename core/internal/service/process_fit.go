package service

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	p "github.com/bivlabs/biv/core/protocol"
)

type ProcessFit struct{ Threads *Threads }

func (s ProcessFit) Fit(ctx context.Context, who control.Principal, q p.ProcessFitParams) (p.Empty, error) {
	if err := require(who, "control"); err != nil {
		return p.Empty{}, err
	}
	if _, err := s.Threads.history(ctx, who, q.Thread); err != nil {
		return p.Empty{}, err
	}
	err := s.Threads.Engine.Processes.Fit(ctx, string(q.Thread), q.Cols, q.Rows)
	if errors.Is(err, processes.ErrInvalid) {
		err = core.ErrInvalid
	}
	return p.Empty{}, err
}
