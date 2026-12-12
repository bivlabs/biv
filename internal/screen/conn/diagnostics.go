package conn

import (
	"context"

	p "github.com/bivlabs/biv/core/protocol"
)

type Diagnostics struct{ client *Client }

func OpenDiagnostics(ctx context.Context, cfg Config, managementCapability string) (*Diagnostics, error) {
	cfg.NoReconnect = true
	c, err := open(ctx, cfg, managementCapability, p.AttachParams{}, true)
	if err != nil {
		return nil, err
	}
	return &Diagnostics{client: c}, nil
}

func (d *Diagnostics) Close() { d.client.Close() }

func (d *Diagnostics) Read(ctx context.Context, turn p.TurnID) (p.TurnDiagnostics, error) {
	return call[p.TurnDiagnostics](ctx, d.client, p.TurnDiagnosticsMethod, p.TurnDiagnosticsParams{Turn: turn})
}
