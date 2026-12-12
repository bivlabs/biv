package service

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	p "github.com/bivlabs/biv/core/protocol"
)

type BrowserLogins interface {
	StartCurrent(context.Context, string, string) (authflow.Info, error)
	Cancel(context.Context, string) (authflow.Info, error)
	Pending() (bool, <-chan struct{})
}

type AccountRoute interface {
	Status(context.Context) claudecode.Status
	Enable(context.Context, string, bool) (claudecode.Status, error)
	Disable(context.Context) (claudecode.Status, error)
	Changed() <-chan struct{}
}

type Accounts struct {
	Language      *Language
	vault         *access.Manager
	logins        BrowserLogins
	route         AccountRoute
	own           delegatedLogins
	routeMu       sync.Mutex
	routeRequests map[string]routeReceipt
	ctx           context.Context
	stop          context.CancelFunc
	wg            sync.WaitGroup

	mu             sync.Mutex
	last           []p.AuthState
	bindings       map[string]string
	bindingChanged chan struct{}
	publish        func(p.AuthState) error
}

func NewAccounts(ctx context.Context, vault *access.Manager, logins BrowserLogins, route AccountRoute) *Accounts {
	ctx, stop := context.WithCancel(ctx)
	return &Accounts{ctx: ctx, stop: stop, vault: vault, logins: logins, route: route, routeRequests: make(map[string]routeReceipt)}
}

func (a *Accounts) Close() {
	a.stop()
	a.wg.Wait()
	a.own.wg.Wait()
}

func (a *Accounts) Status(ctx context.Context, who control.Principal, _ p.Empty) (p.AuthStatusResult, error) {
	if err := require(who, "auth.read"); err != nil {
		return p.AuthStatusResult{}, err
	}
	result, _, err := a.read(ctx)
	return result, accountError(err)
}

func (a *Accounts) Login(ctx context.Context, who control.Principal, q p.AuthLoginParams) (p.AuthLoginResult, error) {
	var out p.AuthLoginResult
	if err := require(who, control.ManageGrant); err != nil {
		return out, err
	}
	if q.RequestKey == "" || len(q.RequestKey) > 128 {
		return out, core.ErrInvalid
	}
	client := who.Descriptor().ID
	switch provider.Name(q.Provider) {
	case provider.OpenAI:
		if q.AcceptTerms {
			return out, core.ErrInvalid
		}
		info, err := a.logins.StartCurrent(ctx, client, q.RequestKey)
		if err != nil {
			return out, accountError(err)
		}
		switch info.State {
		case authflow.Completed, authflow.Exchanging:
			out.Login = info.LoginID
		case authflow.AwaitingAuthorization:
			out = p.AuthLoginResult{Login: info.LoginID, URL: info.AuthorizationURL}
		default:
			return out, core.ErrConflict
		}
		status, _, err := a.read(ctx)
		if err == nil && info.State != authflow.Completed {
			for _, account := range status.Providers {
				if account.Provider == q.Provider && account.State != p.SignedIn && account.Display.Doing == "" {
					return p.AuthLoginResult{}, core.ErrConflict
				}
			}
		}
		if err != nil {
			return p.AuthLoginResult{}, accountError(err)
		}
		return out, nil
	case provider.Anthropic:
		t, err := a.admitRoute(ctx, client, q)
		if err != nil {
			return out, err
		}
		out, err = a.own.wait(ctx, t)
		if err != nil {
			return p.AuthLoginResult{}, accountError(err)
		}
	default:
		return out, core.ErrInvalid
	}
	_, _, err := a.read(ctx)
	if err != nil {
		return p.AuthLoginResult{}, accountError(err)
	}
	return out, nil
}

func (a *Accounts) Cancel(ctx context.Context, who control.Principal, q p.AuthCancelParams) (p.Empty, error) {
	if err := require(who, control.ManageGrant); err != nil {
		return p.Empty{}, err
	}
	if q.RequestKey == "" || len(q.RequestKey) > 128 || q.Login == "" {
		return p.Empty{}, core.ErrInvalid
	}
	if handled, err := a.own.cancel(ctx, q.Login); err != nil {
		return p.Empty{}, err
	} else if !handled {
		if _, err := a.logins.Cancel(ctx, q.Login); err != nil {
			return p.Empty{}, accountError(err)
		}
	}
	_, _, err := a.read(ctx)
	return p.Empty{}, accountError(err)
}

func (a *Accounts) Logout(ctx context.Context, who control.Principal, q p.AuthLogoutParams) (p.AuthStatusResult, error) {
	var out p.AuthStatusResult
	if err := require(who, control.ManageGrant); err != nil {
		return out, err
	}
	if q.RequestKey == "" || len(q.RequestKey) > 128 {
		return out, core.ErrInvalid
	}
	switch provider.Name(q.Provider) {
	case provider.OpenAI:
		key := hash([]byte("auth/logout\x00" + who.Descriptor().ID + "\x00" + q.RequestKey))
		s, err := a.vault.Status(ctx, provider.OpenAI, provider.OAuth)
		if err != nil {
			return out, accountError(err)
		}
		if _, found, err := a.vault.LookupChange(ctx, key); err != nil {
			return out, accountError(err)
		} else if !found {
			_, err = a.vault.Change(ctx, access.ChangeInput{RequestID: key, Provider: provider.OpenAI, Mode: provider.OAuth,
				ExpectedRevision: s.Revision, Operation: access.Delete})
			if err != nil {
				return out, accountError(err)
			}
		}
	case provider.Anthropic:
		if err := a.disableRoute(ctx, who.Descriptor().ID, q.RequestKey); err != nil {
			return out, accountError(err)
		}
	default:
		return out, core.ErrInvalid
	}
	out, _, err := a.read(ctx)
	return out, accountError(err)
}

var errAccountUnavailable = errors.New("account operation unavailable")

func accountError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, core.ErrInvalid), errors.Is(err, authflow.ErrInvalid), errors.Is(err, authflow.ErrUnsupported), errors.Is(err, provider.ErrInvalidInput):
		return core.ErrInvalid
	case errors.Is(err, claudecode.ErrNotInstalled):
		return fmt.Errorf("%w: install the subscription app before signing in", core.ErrInvalid)
	case errors.Is(err, access.ErrBindingMismatch):
		return access.ErrBindingMismatch
	case errors.Is(err, provider.ErrCredentials), errors.Is(err, provider.ErrAuthentication):
		return provider.ErrCredentials
	case errors.Is(err, core.ErrNotFound), errors.Is(err, authflow.ErrNotFound):
		return core.ErrNotFound
	case errors.Is(err, core.ErrConflict), errors.Is(err, authflow.ErrConflict), errors.Is(err, authflow.ErrActive), errors.Is(err, access.ErrRevisionConflict),
		errors.Is(err, access.ErrRequestConflict), errors.Is(err, access.ErrInUse):
		return core.ErrConflict
	default:
		return errAccountUnavailable
	}
}
