package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) PendingWork(ctx context.Context, workspace string, limit int, cursor string) (protocol.WorkPendingPage, error) {
	if limit == 0 {
		limit = 50
	}
	if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace || strings.ContainsRune(workspace, 0) || limit < 1 || limit > 200 {
		return protocol.WorkPendingPage{}, fmt.Errorf("%w: pending work requires a canonical workspace and limit 1..200", protocol.ErrInvalid)
	}
	q := url.Values{"workspace": {workspace}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	data, err := c.workCall(ctx, http.MethodGet, "/v1/work/pending?"+q.Encode(), nil, http.StatusOK)
	if err != nil {
		return protocol.WorkPendingPage{}, err
	}
	return protocol.DecodeWorkPendingPage(data, workspace, limit, cursor)
}
