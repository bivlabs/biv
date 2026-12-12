package service

import (
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func turnPathFrom(o *p.TurnOptions, req core.Request) *string {
	if o == nil || o.ExecutionPath == nil || !req.AllowExec || req.Fork != nil {
		return nil
	}
	path := *o.ExecutionPath
	return &path
}
