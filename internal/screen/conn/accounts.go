package conn

import (
	"context"

	p "github.com/bivlabs/biv/core/protocol"
)

type Accounts struct{ client *Client }

func OpenAccounts(ctx context.Context, cfg Config, managementCapability string) (*Accounts, error) {
	c, err := open(ctx, cfg, managementCapability, p.AttachParams{}, true)
	if err != nil {
		return nil, err
	}
	return &Accounts{client: c}, nil
}

func (a *Accounts) Close() { a.client.Close() }

func (c *Client) OpenAccounts(ctx context.Context, managementCapability string) (*Accounts, error) {
	return OpenAccounts(ctx, c.cfg, managementCapability)
}

func (c *Client) AccountStatus(ctx context.Context) (p.AuthStatusResult, error) {
	return call[p.AuthStatusResult](ctx, c, "auth/status", p.Empty{})
}

func (a *Accounts) Login(ctx context.Context, v p.AuthLoginParams) (p.AuthLoginResult, error) {
	return call[p.AuthLoginResult](ctx, a.client, "auth/login", v)
}

func (a *Accounts) Cancel(ctx context.Context, v p.AuthCancelParams) error {
	_, err := call[p.Empty](ctx, a.client, "auth/cancel", v)
	return err
}

func (a *Accounts) Logout(ctx context.Context, v p.AuthLogoutParams) (p.AuthStatusResult, error) {
	return call[p.AuthStatusResult](ctx, a.client, "auth/logout", v)
}
