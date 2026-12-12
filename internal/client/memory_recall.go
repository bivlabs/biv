package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Gate(ctx context.Context, request protocol.MemoryGateRequest) (protocol.MemoryGate, error) {
	if err := request.Validate(); err != nil {
		return protocol.MemoryGate{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.MemoryGate{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/gate", body)
	if err != nil {
		return protocol.MemoryGate{}, err
	}
	var gate protocol.MemoryGate
	if err := json.Unmarshal(data, &gate); err != nil {
		return protocol.MemoryGate{}, err
	}
	return gate, gate.Check(request.Point)
}

func (c *Client) SearchConversations(ctx context.Context, query protocol.ConversationQuery) (protocol.ConversationSearch, error) {
	if err := query.Validate(); err != nil {
		return protocol.ConversationSearch{}, err
	}
	values := url.Values{"scope": {query.Scope}, "workspace": {query.Workspace}, "q": {query.Query}}
	if query.SessionID != "" {
		values.Set("session_id", query.SessionID)
	}
	if query.Limit != 0 {
		values.Set("limit", strconv.Itoa(query.Limit))
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/memory/conversations?"+values.Encode(), nil)
	if err != nil {
		return protocol.ConversationSearch{}, err
	}
	var search protocol.ConversationSearch
	if err := json.Unmarshal(data, &search); err != nil {
		return protocol.ConversationSearch{}, err
	}
	return search, search.Check(query)
}
