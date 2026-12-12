package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Usage(ctx context.Context, workspace string, days int) (protocol.UsageReport, error) {
	if workspace != "" {
		if !filepath.IsAbs(workspace) {
			return protocol.UsageReport{}, fmt.Errorf("%w: absolute workspace required", protocol.ErrInvalid)
		}
		workspace = filepath.Clean(workspace)
	}
	path := "/v1/usage?workspace=" + url.QueryEscape(workspace)
	if days != 0 {
		path += "&days=" + strconv.Itoa(days)
	}
	data, err := c.call(ctx, http.MethodGet, path, nil)
	if err != nil {
		return protocol.UsageReport{}, err
	}
	var report protocol.UsageReport
	if err := json.Unmarshal(data, &report); err != nil {
		return protocol.UsageReport{}, err
	}
	if report.Workspace != workspace {
		return protocol.UsageReport{}, fmt.Errorf("%w: usage scope differs from request", protocol.ErrProtocol)
	}
	return report, nil
}

func (c *Client) Resources(ctx context.Context, workspace string) (protocol.Resources, error) {
	if !filepath.IsAbs(workspace) {
		return protocol.Resources{}, fmt.Errorf("%w: absolute workspace required", protocol.ErrInvalid)
	}
	workspace = filepath.Clean(workspace)
	data, err := c.call(ctx, http.MethodGet, "/v1/resources?workspace="+url.QueryEscape(workspace), nil)
	if err != nil {
		return protocol.Resources{}, err
	}
	var report protocol.Resources
	if err := json.Unmarshal(data, &report); err != nil {
		return protocol.Resources{}, err
	}
	if report.Workspace != workspace {
		return protocol.Resources{}, fmt.Errorf("%w: resource scope differs from request", protocol.ErrProtocol)
	}
	return report, nil
}
