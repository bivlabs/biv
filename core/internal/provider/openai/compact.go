package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/provider"
)

var _ provider.Compactor = (*Client)(nil)

func (c *Client) Compact(ctx context.Context, input provider.Input) (provider.Compacted, error) {
	input.ImageGeneration = false
	input.WorkDisposition = false
	wire, endpoint, err := makeRequest(input)
	if err != nil {
		return provider.Compacted{}, err
	}
	if input.Credential.Mode == provider.OAuth {
		return c.compactSubscription(ctx, input, wire, endpoint)
	}
	payload := struct {
		Model        string      `json:"model"`
		Instructions string      `json:"instructions"`
		Input        []inputItem `json:"input"`
		CacheKey     string      `json:"prompt_cache_key,omitempty"`
	}{wire.Model, wire.Instructions, wire.Input, wire.PromptCacheKey}
	body, err := json.Marshal(payload)
	if err != nil {
		return provider.Compacted{}, provider.ErrInvalidInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/compact", bytes.NewReader(body))
	if err != nil {
		return provider.Compacted{}, provider.ErrInvalidInput
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+input.Credential.AccessToken)
	if input.Credential.Mode == provider.OAuth {
		req.Header.Set("ChatGPT-Account-Id", input.Credential.AccountID)
		req.Header.Set("originator", originator)
	}
	resp, err := c.send(req)
	if err != nil {
		return provider.Compacted{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (16<<20)+1))
	if ctx.Err() != nil {
		return provider.Compacted{}, ctx.Err()
	}
	if err != nil || len(data) > 16<<20 {
		return provider.Compacted{}, ErrProtocol
	}
	var result struct {
		Object string            `json:"object"`
		Output []json.RawMessage `json:"output"`
		Usage  *responseUsage    `json:"usage"`
	}
	if json.Unmarshal(data, &result) != nil {
		return provider.Compacted{}, ErrProtocol
	}
	var compacted provider.Compacted
	if result.Usage != nil {
		compacted.Usage, err = result.Usage.normalized()
		if err != nil {
			return provider.Compacted{}, err
		}
	}
	if result.Object != "response.compaction" || len(result.Output) == 0 {
		return compacted, provider.ErrCompaction
	}
	found := false
	for _, raw := range result.Output {
		var item struct {
			Type      string `json:"type"`
			Name      string `json:"name"`
			Encrypted string `json:"encrypted_content"`
		}
		if !jsonObject(raw) || json.Unmarshal(raw, &item) != nil || item.Type == "" {
			return compacted, ErrProtocol
		}
		if item.Type == "function_call" && input.WorkWire().Private(item.Name) {
			return compacted, provider.ErrCompaction
		}
		if item.Type == "compaction" {
			if item.Encrypted == "" {
				return compacted, provider.ErrCompaction
			}
			found = true
		}
	}
	if !found {
		return compacted, provider.ErrCompaction
	}
	compacted.Messages, err = compactedMessages(input, result.Output)
	return compacted, err
}
