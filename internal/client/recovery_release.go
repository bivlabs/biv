package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) WorkspaceHolds(ctx context.Context, workspace string) (protocol.WorkspaceHolds, error) {
	if !filepath.IsAbs(workspace) {
		return protocol.WorkspaceHolds{}, fmt.Errorf("%w: workspace must be absolute", protocol.ErrInvalid)
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/workspaces/holds?"+url.Values{"workspace": {workspace}}.Encode(), nil)
	if err != nil {
		return protocol.WorkspaceHolds{}, err
	}
	var holds protocol.WorkspaceHolds
	if err := json.Unmarshal(data, &holds); err != nil {
		return protocol.WorkspaceHolds{}, err
	}
	if err := holds.Validate(); err != nil {
		return protocol.WorkspaceHolds{}, err
	}
	return holds, nil
}

func (c *Client) ReleaseHold(ctx context.Context, input protocol.HoldRelease) (protocol.HoldReleaseReceipt, error) {
	if err := input.Validate(); err != nil {
		return protocol.HoldReleaseReceipt{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.HoldReleaseReceipt{}, fmt.Errorf("encode hold release: %w", err)
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/recovery/releases", body)
	if err != nil {
		return protocol.HoldReleaseReceipt{}, err
	}
	var receipt protocol.HoldReleaseReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.HoldReleaseReceipt{}, err
	}
	if got := receipt.Release; got.RequestID != input.RequestID || got.Kind != input.Kind || got.ID != input.ID || got.Workspace != input.Workspace {
		return protocol.HoldReleaseReceipt{}, fmt.Errorf("%w: release receipt names another record", protocol.ErrProtocol)
	}
	return receipt, nil
}
