package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SubmitGraph(ctx context.Context, parent string, request protocol.GraphRequest) (protocol.Event, error) {
	if err := protocol.ValidateID(parent); err != nil {
		return protocol.Event{}, err
	}
	if err := request.Validate(); err != nil {
		return protocol.Event{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+parent+"/graphs", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	graph, err := protocol.DecodeGraph(event)
	if err != nil {
		return protocol.Event{}, err
	}
	recorded, err := json.Marshal(graph.Request)
	if err != nil {
		return protocol.Event{}, err
	}
	if event.RunID != parent || !bytes.Equal(recorded, body) {
		return protocol.Event{}, fmt.Errorf("%w: graph admission differs from submitted request", protocol.ErrProtocol)
	}
	return event, nil
}

func (c *Client) Graphs(ctx context.Context, parent string) ([]protocol.GraphView, error) {
	if err := protocol.ValidateID(parent); err != nil {
		return nil, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/runs/"+parent+"/graphs", nil)
	if err != nil {
		return nil, err
	}
	var graphs []protocol.GraphView
	if err := json.Unmarshal(data, &graphs); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, graph := range graphs {
		if graph.ParentRunID != parent || seen[graph.ID] {
			return nil, fmt.Errorf("%w: graph list has mismatched or duplicate identities", protocol.ErrProtocol)
		}
		seen[graph.ID] = true
	}
	return graphs, nil
}

func (c *Client) Graph(ctx context.Context, parent, id string) (protocol.GraphView, error) {
	return c.graphCall(ctx, parent, id, false)
}

func (c *Client) CancelGraph(ctx context.Context, parent, id string) (protocol.GraphView, error) {
	return c.graphCall(ctx, parent, id, true)
}

func (c *Client) graphCall(ctx context.Context, parent, id string, cancel bool) (protocol.GraphView, error) {
	if protocol.ValidateID(parent) != nil || protocol.ValidateID(id) != nil {
		return protocol.GraphView{}, protocol.ErrInvalid
	}
	method, path := http.MethodGet, "/v1/runs/"+parent+"/graphs/"+id
	if cancel {
		method, path = http.MethodPost, path+"/cancel"
	}
	data, err := c.call(ctx, method, path, nil)
	if err != nil {
		return protocol.GraphView{}, err
	}
	var graph protocol.GraphView
	if err := json.Unmarshal(data, &graph); err != nil {
		return protocol.GraphView{}, err
	}
	if graph.ID != id || graph.ParentRunID != parent {
		return protocol.GraphView{}, fmt.Errorf("%w: graph identity differs from request", protocol.ErrProtocol)
	}
	return graph, nil
}
