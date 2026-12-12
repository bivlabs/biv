package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) StartShell(ctx context.Context, input protocol.ShellRequest) (protocol.Process, error) {
	if err := input.Validate(); err != nil {
		return protocol.Process{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.Process{}, fmt.Errorf("encode shell command: %w", err)
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/shell", body)
	if err != nil {
		return protocol.Process{}, err
	}
	var record protocol.Process
	if err := json.Unmarshal(data, &record); err != nil {
		return protocol.Process{}, err
	}
	if record.Request.RequestID != input.RequestID || record.Owner.Workspace != input.Workspace {
		return protocol.Process{}, fmt.Errorf("%w: shell process identity differs", protocol.ErrProtocol)
	}
	return record, nil
}

func (c *Client) PastInputs(ctx context.Context, limit int) ([]protocol.PastInput, error) {
	path := "/v1/inputs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	data, err := c.call(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Inputs []protocol.PastInput `json:"inputs"`
	}
	if err := json.Unmarshal(data, &listed); err != nil {
		return nil, err
	}
	return listed.Inputs, nil
}

func (c *Client) Interrupt(ctx context.Context, input protocol.RecallRequest) (protocol.RecallReceipt, error) {
	return c.recall(ctx, "/v1/sessions/interrupt", input)
}

func (c *Client) Dequeue(ctx context.Context, input protocol.RecallRequest) (protocol.RecallReceipt, error) {
	return c.recall(ctx, "/v1/sessions/dequeue", input)
}

func (c *Client) recall(ctx context.Context, path string, input protocol.RecallRequest) (protocol.RecallReceipt, error) {
	if err := input.Validate(); err != nil {
		return protocol.RecallReceipt{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.RecallReceipt{}, fmt.Errorf("encode recall: %w", err)
	}
	data, err := c.call(ctx, http.MethodPost, path, body)
	if err != nil {
		return protocol.RecallReceipt{}, err
	}
	var receipt protocol.RecallReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.RecallReceipt{}, err
	}
	if receipt.RequestID != input.RequestID {
		return protocol.RecallReceipt{}, fmt.Errorf("%w: recall receipt identity differs", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) QuitWorkspace(ctx context.Context, input protocol.WorkspaceQuitRequest) (protocol.WorkspaceQuitReceipt, error) {
	if err := input.Validate(); err != nil {
		return protocol.WorkspaceQuitReceipt{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.WorkspaceQuitReceipt{}, fmt.Errorf("encode workspace quit: %w", err)
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/workspaces/quit", body)
	if err != nil {
		return protocol.WorkspaceQuitReceipt{}, err
	}
	var receipt protocol.WorkspaceQuitReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.WorkspaceQuitReceipt{}, err
	}
	if receipt.RequestID != input.RequestID || receipt.Workspace != input.Workspace {
		return protocol.WorkspaceQuitReceipt{}, fmt.Errorf("%w: workspace quit receipt identity differs", protocol.ErrProtocol)
	}
	return receipt, nil
}
