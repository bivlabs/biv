package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Features(ctx context.Context) ([]string, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/capabilities", nil)
	if err != nil {
		return nil, err
	}
	var info protocol.RuntimeInfo
	if json.Unmarshal(data, &info) != nil || info.Product != "biv-core" || info.Version != 1 {
		return nil, fmt.Errorf("%w: capabilities response", protocol.ErrProtocol)
	}
	return info.Features, nil
}
