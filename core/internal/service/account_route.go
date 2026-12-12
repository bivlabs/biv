package service

import (
	"context"
	"fmt"

	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

type routeReceipt struct {
	terms   bool
	attempt *delegatedAttempt
}

func (a *Accounts) admitRoute(ctx context.Context, client string, q p.AuthLoginParams) (*delegatedAttempt, error) {
	a.routeMu.Lock()
	defer a.routeMu.Unlock()
	key := "login\x00" + client + "\x00" + q.RequestKey
	if r, ok := a.routeRequests[key]; ok {
		if r.terms != q.AcceptTerms {
			return nil, core.ErrConflict
		}
		return r.attempt, nil
	}
	if len(a.routeRequests) >= 4096 {
		return nil, core.ErrClosed
	}
	status := a.route.Status(ctx)
	if !status.Enabled {
		if !q.AcceptTerms {
			return nil, fmt.Errorf("%w: accept the subscription terms before signing in", core.ErrInvalid)
		}
		var err error
		status, err = a.route.Enable(ctx, "", true)
		if err != nil {
			return nil, accountError(err)
		}
	}
	r := routeReceipt{terms: q.AcceptTerms}
	if !status.SignedIn {
		var err error
		r.attempt, err = a.own.admit(a.ctx, client, q.RequestKey, status)
		if err != nil {
			return nil, err
		}
	}
	a.routeRequests[key] = r
	return r.attempt, nil
}

func (a *Accounts) disableRoute(ctx context.Context, client, request string) error {
	a.routeMu.Lock()
	defer a.routeMu.Unlock()
	key := "logout\x00" + client + "\x00" + request
	if _, ok := a.routeRequests[key]; ok {
		return nil
	}
	if len(a.routeRequests) >= 4096 {
		return core.ErrClosed
	}
	if t := a.own.current; t != nil {
		if _, err := a.own.cancel(ctx, t.id); err != nil {
			return err
		}
	}
	if _, err := a.route.Disable(ctx); err != nil {
		return err
	}
	a.routeRequests[key] = routeReceipt{}
	return nil
}
