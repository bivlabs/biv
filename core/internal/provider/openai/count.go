package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.TokenCounter = (*Client)(nil)

func (*Client) TokenCounting(mode provider.AuthMode) provider.TokenCountKind {
	if mode == provider.APIKey {
		return provider.ProviderCount
	}
	return ""
}

func (c *Client) CountTokens(ctx context.Context, input provider.Input) (provider.TokenCount, error) {
	if c.TokenCounting(input.Credential.Mode) == "" {
		return provider.TokenCount{}, provider.ErrTokenCounting
	}
	wire, endpoint, err := makeRequest(input)
	if err != nil {
		return provider.TokenCount{}, err
	}
	payload := struct {
		Model        string      `json:"model"`
		Instructions string      `json:"instructions"`
		Input        []inputItem `json:"input"`
		Tools        []tool      `json:"tools,omitempty"`
		Truncation   string      `json:"truncation"`
	}{wire.Model, wire.Instructions, wire.Input, wire.Tools, "disabled"}
	body, err := json.Marshal(payload)
	if err != nil {
		return provider.TokenCount{}, provider.ErrInvalidInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/input_tokens", bytes.NewReader(body))
	if err != nil {
		return provider.TokenCount{}, provider.ErrInvalidInput
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+input.Credential.AccessToken)
	resp, err := c.send(req)
	if err != nil {
		return provider.TokenCount{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if ctx.Err() != nil {
		return provider.TokenCount{}, ctx.Err()
	}
	if err != nil || len(data) > 64<<10 {
		return provider.TokenCount{}, ErrProtocol
	}
	var count struct {
		Object string `json:"object"`
		Input  *int64 `json:"input_tokens"`
	}
	if json.Unmarshal(data, &count) != nil || count.Object != "response.input_tokens" || count.Input == nil || *count.Input < 0 {
		return provider.TokenCount{}, ErrProtocol
	}
	return provider.TokenCount{InputTokens: *count.Input, Kind: provider.ProviderCount,
		Source: "openai.responses.input_tokens"}, nil
}
