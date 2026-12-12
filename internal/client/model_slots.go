package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ModelSlots(ctx context.Context) ([]protocol.ModelSlot, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/models/slots", nil)
	if err != nil {
		return nil, err
	}
	return decodeModelSlots(data)
}

func (c *Client) SetModelSlots(ctx context.Context, slots []protocol.ModelSlot) ([]protocol.ModelSlot, error) {
	if err := protocol.ValidateModelSlots(slots); err != nil {
		return nil, err
	}
	body, err := json.Marshal(struct {
		Slots []protocol.ModelSlot `json:"slots"`
	}{slots})
	if err != nil {
		return nil, err
	}
	data, err := c.call(ctx, http.MethodPut, "/v1/models/slots", body)
	if err != nil {
		return nil, err
	}
	return decodeModelSlots(data)
}

func decodeModelSlots(data []byte) ([]protocol.ModelSlot, error) {
	var body struct {
		Slots []protocol.ModelSlot `json:"slots"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Slots == nil {
		return nil, fmt.Errorf("%w: model slots response", protocol.ErrProtocol)
	}
	if err := protocol.ValidateModelSlots(body.Slots); err != nil {
		return nil, fmt.Errorf("%w: model slots response: %v", protocol.ErrProtocol, err)
	}
	return body.Slots, nil
}

func ModelSlotsDocument(ctx context.Context, c *Client) (json.RawMessage, error) {
	return c.call(ctx, http.MethodGet, "/v1/models/slots", nil)
}

func SetModelSlotsDocument(ctx context.Context, c *Client, document []byte) (json.RawMessage, error) {
	return c.call(ctx, http.MethodPut, "/v1/models/slots", document)
}
