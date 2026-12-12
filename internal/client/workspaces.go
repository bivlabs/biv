package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) InspectWorkspace(ctx context.Context, workspace string) (protocol.WorkspaceInspection, error) {
	if !protocol.LabelWorkspace(workspace) {
		return protocol.WorkspaceInspection{}, protocol.ErrInvalid
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/workspaces/inspect?"+url.Values{"workspace": {workspace}}.Encode(), nil)
	if err != nil {
		return protocol.WorkspaceInspection{}, err
	}
	var result protocol.WorkspaceInspection
	if err := json.Unmarshal(data, &result); err != nil {
		return protocol.WorkspaceInspection{}, err
	}
	if result.Workspace != workspace {
		return protocol.WorkspaceInspection{}, fmt.Errorf("%w: different workspace in observation", protocol.ErrProtocol)
	}
	return result, nil
}
