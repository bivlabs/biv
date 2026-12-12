package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Model(ctx context.Context, query protocol.ModelQuery) (protocol.ModelInfo, error) {
	if err := query.Validate(); err != nil {
		return protocol.ModelInfo{}, err
	}
	values := url.Values{
		"provider": {query.Provider},
		"auth":     {query.Auth},
		"model":    {query.Model},
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/models?"+values.Encode(), nil)
	if err != nil {
		return protocol.ModelInfo{}, err
	}
	var info protocol.ModelInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return protocol.ModelInfo{}, err
	}
	if info.Provider != query.Provider || info.Auth != query.Auth || info.RequestedModel != query.Model {
		return protocol.ModelInfo{}, fmt.Errorf("%w: model metadata belongs to a different requested route", protocol.ErrProtocol)
	}
	return info, nil
}
