package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ModelDefault(ctx context.Context) (*protocol.ModelDefault, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/models/default", nil)
	if err != nil {
		return nil, err
	}
	return decodeModelDefault(data)
}

func (c *Client) SetModelDefault(ctx context.Context, value protocol.ModelDefault) (protocol.ModelDefault, error) {
	if err := value.Validate(); err != nil {
		return protocol.ModelDefault{}, err
	}
	body, err := json.Marshal(value)
	if err != nil {
		return protocol.ModelDefault{}, err
	}
	data, err := c.call(ctx, http.MethodPut, "/v1/models/default", body)
	if err != nil {
		return protocol.ModelDefault{}, err
	}
	pinned, err := decodeModelDefault(data)
	if err != nil {
		return protocol.ModelDefault{}, err
	}
	if pinned == nil {
		return protocol.ModelDefault{}, fmt.Errorf("%w: pinned default missing from the response", protocol.ErrProtocol)
	}
	return *pinned, nil
}

func (c *Client) ClearModelDefault(ctx context.Context) error {
	_, err := c.call(ctx, http.MethodDelete, "/v1/models/default", nil)
	return err
}

func decodeModelDefault(data []byte) (*protocol.ModelDefault, error) {
	var body struct {
		Default *protocol.ModelDefault `json:"default"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("%w: pinned default response", protocol.ErrProtocol)
	}
	if body.Default == nil {
		return nil, nil
	}
	if err := body.Default.Validate(); err != nil {
		return nil, fmt.Errorf("%w: pinned default response: %v", protocol.ErrProtocol, err)
	}
	return body.Default, nil
}

func ModelDefaultDocument(ctx context.Context, c *Client) (json.RawMessage, error) {
	return c.call(ctx, http.MethodGet, "/v1/models/default", nil)
}

func SetModelDefaultDocument(ctx context.Context, c *Client, document []byte) (json.RawMessage, error) {
	return c.call(ctx, http.MethodPut, "/v1/models/default", document)
}
