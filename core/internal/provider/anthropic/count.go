package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.TokenCounter = (*Client)(nil)

func (*Client) TokenCounting(mode provider.AuthMode) provider.TokenCountKind {
	switch mode {
	case provider.APIKey:
		return provider.ProviderEstimate
	default:
		return ""
	}
}

func (c *Client) CountTokens(ctx context.Context, input provider.Input) (provider.TokenCount, error) {
	if c.TokenCounting(input.Credential.Mode) == "" {
		return provider.TokenCount{}, provider.ErrTokenCounting
	}
	wire, err := buildRequest(input)
	if err != nil {
		return provider.TokenCount{}, err
	}
	payload := struct {
		Model    string          `json:"model"`
		System   []contentBlock  `json:"system,omitempty"`
		Messages []wireMessage   `json:"messages"`
		Tools    []wireTool      `json:"tools,omitempty"`
		Thinking *thinkingConfig `json:"thinking,omitempty"`
	}{wire.Model, wire.System, wire.Messages, wire.Tools, wire.Thinking}
	body, err := json.Marshal(payload)
	if err != nil {
		return provider.TokenCount{}, provider.ErrInvalidInput
	}
	req, err := newJSONRequest(ctx, input.Credential, messagesURL+"/count_tokens", body, false, wire.hasCompaction)
	if err != nil {
		return provider.TokenCount{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return provider.TokenCount{}, ctx.Err()
		}
		return provider.TokenCount{}, errTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return provider.TokenCount{}, messageError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if ctx.Err() != nil {
		return provider.TokenCount{}, ctx.Err()
	}
	if err != nil || len(data) > 64<<10 {
		return provider.TokenCount{}, errProtocol
	}
	var count struct {
		Input *int64 `json:"input_tokens"`
	}
	if json.Unmarshal(data, &count) != nil || count.Input == nil || *count.Input < 0 {
		return provider.TokenCount{}, errProtocol
	}
	return provider.TokenCount{InputTokens: *count.Input, Kind: provider.ProviderEstimate,
		Source: "anthropic.messages.count_tokens"}, nil
}
