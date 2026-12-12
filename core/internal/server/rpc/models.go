package rpc

import (
	"context"
	"fmt"

	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func RegisterModels(ctx context.Context, s *Server, v *View, ops service.Models) (func(), error) {
	if v == nil || ops.Roster == nil || ops.Quota == nil {
		return nil, fmt.Errorf("models require a view, roster and subscription readings")
	}
	for name, h := range map[string]Handler{"quota/read": method(ops.Quota.Read), "quota/usage": method(ops.Usage), "model/list": method(ops.List), "model/select": method(ops.Select)} {
		if err := s.Register(name, h); err != nil {
			return nil, err
		}
	}
	stop, err := ops.Quota.Observe(ctx, func(q p.QuotaResult) error { return PublishState(v, q) })
	if err != nil {
		return nil, err
	}
	v.mu.Lock()
	v.models = true
	v.mu.Unlock()
	return stop, nil
}
