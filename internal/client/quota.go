package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) QuotaStatuses(ctx context.Context) ([]protocol.QuotaStatus, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/quota", nil)
	if err != nil {
		return nil, err
	}
	var body struct {
		Statuses []protocol.QuotaStatus `json:"statuses"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("%w: quota status response", protocol.ErrProtocol)
	}
	for _, status := range body.Statuses {
		if err := status.Validate(); err != nil {
			return nil, err
		}
	}
	return body.Statuses, nil
}

func (c *Client) QueryQuota(ctx context.Context, provider string) (protocol.QuotaStatus, error) {
	query := url.Values{"provider": {provider}, "auth": {"oauth"}}
	data, err := c.call(ctx, http.MethodGet, "/v1/quota/query?"+query.Encode(), nil)
	if err != nil {
		return protocol.QuotaStatus{}, err
	}
	var status protocol.QuotaStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return protocol.QuotaStatus{}, fmt.Errorf("%w: quota query response", protocol.ErrProtocol)
	}
	if err := status.Validate(); err != nil {
		return protocol.QuotaStatus{}, err
	}
	return status, nil
}
