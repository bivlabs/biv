package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ReviewLSPEdit(ctx context.Context, runID string, input protocol.LSPEditRequest) (protocol.Event, error) {
	if protocol.ValidateID(runID) != nil || input.Validate() != nil {
		return protocol.Event{}, protocol.ErrInvalid
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+runID+"/lsp-reviews", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	review, err := protocol.DecodeLSPEditReview(event)
	recorded, encodeErr := json.Marshal(review.Request)
	if err != nil || encodeErr != nil || event.RunID != runID || !bytes.Equal(recorded, body) {
		return protocol.Event{}, fmt.Errorf("%w: LSP review differs from the submitted target or query", protocol.ErrProtocol)
	}
	return event, nil
}

func (c *Client) DecideLSPEdit(ctx context.Context, runID string, input protocol.LSPEditDecision) (protocol.Event, error) {
	if protocol.ValidateID(runID) != nil || input.Validate() != nil {
		return protocol.Event{}, protocol.ErrInvalid
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+runID+"/lsp-decisions", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	receipt, err := protocol.DecodeLSPEditReceipt(event)
	if err != nil || event.RunID != runID || receipt.Input != input {
		return protocol.Event{}, fmt.Errorf("%w: LSP decision differs from the selected action", protocol.ErrProtocol)
	}
	return event, nil
}
