package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) LSPServers(ctx context.Context) ([]protocol.LSPServer, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/lsp", nil)
	if err != nil {
		return nil, err
	}
	var servers []protocol.LSPServer
	if err := json.Unmarshal(data, &servers); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, server := range servers {
		if seen[server.ID] {
			return nil, fmt.Errorf("%w: duplicate language server ID", protocol.ErrProtocol)
		}
		seen[server.ID] = true
	}
	return servers, nil
}

func (c *Client) LSPServer(ctx context.Context, id string) (protocol.LSPServer, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.LSPServer{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/lsp/"+url.PathEscape(id), nil)
	if err != nil {
		return protocol.LSPServer{}, err
	}
	var server protocol.LSPServer
	if err := json.Unmarshal(data, &server); err != nil {
		return protocol.LSPServer{}, err
	}
	if server.ID != id {
		return protocol.LSPServer{}, fmt.Errorf("%w: wrong language server identity", protocol.ErrProtocol)
	}
	return server, nil
}

func (c *Client) QueryLSP(ctx context.Context, id string, query protocol.LSPQueryRequest) (protocol.LSPQueryReply, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.LSPQueryReply{}, err
	}
	if err := query.Validate(); err != nil {
		return protocol.LSPQueryReply{}, err
	}
	body, err := json.Marshal(query)
	if err != nil {
		return protocol.LSPQueryReply{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/lsp/"+url.PathEscape(id)+"/query", body)
	if err != nil {
		return protocol.LSPQueryReply{}, err
	}
	var reply protocol.LSPQueryReply
	if err := json.Unmarshal(data, &reply); err != nil {
		return protocol.LSPQueryReply{}, err
	}
	if reply.Result.ServerID != id || reply.Result.Method != query.Method || reply.Result.Path != query.Path {
		return protocol.LSPQueryReply{}, fmt.Errorf("%w: language result differs from submitted query", protocol.ErrProtocol)
	}
	if query.ProposesEdits() {
		recorded, err := json.Marshal(reply.Result.Query)
		if err != nil || !bytes.Equal(recorded, body) {
			return protocol.LSPQueryReply{}, fmt.Errorf("%w: advanced result changed the original query", protocol.ErrProtocol)
		}
	}
	return reply, nil
}
