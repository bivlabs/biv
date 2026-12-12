package service

import (
	"fmt"

	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func onceFrom(o *p.TurnOptions) (*core.OnceInstruction, error) {
	if o == nil || o.Instruction == "" {
		return nil, nil
	}
	if !p.ValidTurnInstruction(o.Instruction) {
		return nil, fmt.Errorf("%w: an instruction for one request is 1 to %d characters on one line", core.ErrInvalid, p.MaxTurnInstruction)
	}
	return &core.OnceInstruction{Text: o.Instruction}, nil
}
