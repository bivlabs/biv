package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ClaudeCode(ctx context.Context) (protocol.ClaudeCodeStatus, error) {
	raw, err := c.call(ctx, http.MethodGet, "/v1/auth/claude-code", nil)
	if err != nil {
		return protocol.ClaudeCodeStatus{}, err
	}
	return decodeClaudeCode(raw)
}

func (c *Client) SetClaudeCode(ctx context.Context, change protocol.ClaudeCodeChange) (protocol.ClaudeCodeStatus, error) {
	if change.Enabled && !change.AcceptTerms {
		return protocol.ClaudeCodeStatus{}, fmt.Errorf("%w: turning the Claude Code route on needs its terms accepted", protocol.ErrInvalid)
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.ClaudeCodeStatus{}, err
	}
	raw, err := c.call(ctx, http.MethodPost, "/v1/auth/claude-code", body)
	if err != nil {
		return protocol.ClaudeCodeStatus{}, err
	}
	status, err := decodeClaudeCode(raw)
	if err == nil && status.Enabled != change.Enabled {
		return status, fmt.Errorf("%w: the engine did not apply the Claude Code change", protocol.ErrProtocol)
	}
	return status, err
}

func decodeClaudeCode(raw json.RawMessage) (protocol.ClaudeCodeStatus, error) {
	var status protocol.ClaudeCodeStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return protocol.ClaudeCodeStatus{}, fmt.Errorf("%w: Claude Code status: %v", protocol.ErrProtocol, err)
	}
	return status, nil
}
