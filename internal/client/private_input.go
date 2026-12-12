package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SecretPrompt(ctx context.Context, id string) (protocol.SecretPrompt, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.SecretPrompt{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/processes/"+id+"/secret-prompt", nil)
	if err != nil {
		return protocol.SecretPrompt{}, err
	}
	var prompt protocol.SecretPrompt
	if err := json.Unmarshal(data, &prompt); err != nil {
		return protocol.SecretPrompt{}, err
	}
	if prompt.ProcessID != id {
		return protocol.SecretPrompt{}, fmt.Errorf("%w: private prompt belongs to another process", protocol.ErrProtocol)
	}
	return prompt, nil
}

func (c *Client) SendSecret(ctx context.Context, id string, request protocol.SecretSubmission, value []byte) (protocol.ProcessEvent, error) {
	defer clear(value)
	if err := protocol.ValidateID(id); err != nil {
		return protocol.ProcessEvent{}, err
	}
	if err := request.Validate(); err != nil {
		return protocol.ProcessEvent{}, err
	}
	if err := protocol.ValidateSecretValue(value); err != nil {
		return protocol.ProcessEvent{}, err
	}
	body, err := json.Marshal(struct {
		protocol.SecretSubmission
		Data []byte `json:"data"`
	}{request, value})
	if err != nil {
		return protocol.ProcessEvent{}, fmt.Errorf("%w: private input encoding", protocol.ErrInvalid)
	}
	defer clear(body)
	data, err := c.call(ctx, http.MethodPost, "/v1/processes/"+id+"/secret-input", body)
	if err != nil {
		return protocol.ProcessEvent{}, err
	}
	event, err := decodePrivateReceipt(data, id, request.RequestID)
	if err != nil {
		return protocol.ProcessEvent{}, err
	}
	receipt, err := protocol.DecodeSecretReceipt(event)
	if err != nil || receipt.PromptID != request.PromptID || receipt.Sequence != request.Sequence ||
		receipt.SHA256 != request.SHA256 || receipt.State == "attempted" {
		return protocol.ProcessEvent{}, fmt.Errorf("%w: private delivery receipt differs", protocol.ErrProtocol)
	}
	return event, nil
}

func (c *Client) SecretReceipt(ctx context.Context, id, requestID string) (protocol.ProcessEvent, error) {
	if protocol.ValidateID(id) != nil || protocol.ValidateID(requestID) != nil {
		return protocol.ProcessEvent{}, protocol.ErrInvalid
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/processes/"+id+"/secret-receipts/"+requestID, nil)
	if err != nil {
		return protocol.ProcessEvent{}, err
	}
	return decodePrivateReceipt(data, id, requestID)
}

func decodePrivateReceipt(data []byte, id, requestID string) (protocol.ProcessEvent, error) {
	var event protocol.ProcessEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.ProcessEvent{}, fmt.Errorf("%w: private receipt JSON", protocol.ErrProtocol)
	}
	receipt, err := protocol.DecodeSecretReceipt(event)
	if err != nil || event.ProcessID != id || receipt.RequestID != requestID {
		return protocol.ProcessEvent{}, fmt.Errorf("%w: private receipt belongs to another request", protocol.ErrProtocol)
	}
	return event, nil
}
