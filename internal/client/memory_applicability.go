package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) MemoryApplicability(ctx context.Context, query protocol.MemoryApplicabilityQuery) (protocol.MemoryApplicabilityPage, error) {
	if err := query.Validate(); err != nil {
		return protocol.MemoryApplicabilityPage{}, err
	}
	values := url.Values{"workspace": {query.Workspace}, "session_id": {query.SessionID}}
	if query.ID != "" {
		values.Set("id", query.ID)
	}
	if query.LocalUID != "" {
		values.Set("local_uid", query.LocalUID)
		values.Set("local_revision", strconv.FormatUint(query.LocalRevision, 10))
	}
	if query.Limit != 0 {
		values.Set("limit", strconv.Itoa(query.Limit))
	}
	if query.Cursor != "" {
		values.Set("cursor", query.Cursor)
	}
	data, err := c.workCall(ctx, http.MethodGet, "/v1/memory/applicability?"+values.Encode(), nil, http.StatusOK)
	if err != nil {
		return protocol.MemoryApplicabilityPage{}, err
	}
	return protocol.DecodeMemoryApplicabilityPage(data, query)
}

func (c *Client) ChangeMemoryApplicability(ctx context.Context, change protocol.MemoryApplicabilityChange) (protocol.MemoryApplicabilityReceipt, error) {
	if err := change.Validate(); err != nil {
		return protocol.MemoryApplicabilityReceipt{}, err
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.MemoryApplicabilityReceipt{}, err
	}
	data, err := c.workCall(ctx, http.MethodPost, "/v1/memory/applicability", body, http.StatusOK)
	if err != nil {
		return protocol.MemoryApplicabilityReceipt{}, err
	}
	return protocol.DecodeMemoryApplicabilityReceipt(data, change)
}
