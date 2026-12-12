package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SessionLabels(ctx context.Context, workspace string) ([]protocol.SessionLabel, error) {
	if !protocol.LabelWorkspace(workspace) {
		return nil, protocol.ErrInvalid
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/sessions/labels?"+url.Values{"workspace": {workspace}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var labels []protocol.SessionLabel
	if err := json.Unmarshal(data, &labels); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, label := range labels {
		if label.Workspace != workspace || seen[label.SessionID] {
			return nil, fmt.Errorf("%w: duplicate session label or different workspace", protocol.ErrProtocol)
		}
		seen[label.SessionID] = true
	}
	return labels, nil
}

func (c *Client) ChangeSessionLabel(ctx context.Context, input protocol.SessionLabelChange) (protocol.Event, error) {
	if err := input.Validate(); err != nil {
		return protocol.Event{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/sessions/labels", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	recorded, err := protocol.DecodeSessionLabel(event)
	if err != nil || recorded != input {
		return protocol.Event{}, fmt.Errorf("%w: label receipt changed the submitted request", protocol.ErrProtocol)
	}
	return event, nil
}
