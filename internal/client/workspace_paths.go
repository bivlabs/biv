package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) WorkspacePaths(ctx context.Context, workspace string, query protocol.WorkspacePathQuery) ([]protocol.WorkspacePath, error) {
	values := url.Values{"workspace": {workspace}}
	if query.Folder {
		values.Set("dir", query.Dir)
		values.Set("prefix", query.Prefix)
	} else {
		values.Set("query", query.Query)
	}
	if query.Limit > 0 {
		values.Set("limit", strconv.Itoa(query.Limit))
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/workspaces/paths?"+values.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Paths []protocol.WorkspacePath `json:"paths"`
	}
	if err := json.Unmarshal(data, &listed); err != nil {
		return nil, err
	}
	return listed.Paths, nil
}
