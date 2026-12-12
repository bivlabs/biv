package openai

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (c *Client) ModelCatalog(ctx context.Context, credential provider.Credential) (provider.ModelCatalog, error) {
	endpoint, source := "https://api.openai.com/v1/models", "openai.models.list"
	if credential.Mode == provider.OAuth {
		endpoint = strings.TrimSuffix(codexEndpoint, "/responses") + "/models?client_version=99.99.99"
		source = "openai.codex.models"
	}
	data, err := c.readModels(ctx, endpoint, credential)
	if err != nil {
		return provider.ModelCatalog{}, err
	}
	var records []json.RawMessage
	switch credential.Mode {
	case provider.APIKey:
		var body struct {
			Object string            `json:"object"`
			Data   []json.RawMessage `json:"data"`
		}
		if json.Unmarshal(data, &body) != nil || body.Object != "list" || body.Data == nil {
			return provider.ModelCatalog{}, ErrProtocol
		}
		records = body.Data
	case provider.OAuth:
		var body struct {
			Models []json.RawMessage `json:"models"`
		}
		if json.Unmarshal(data, &body) != nil || body.Models == nil {
			return provider.ModelCatalog{}, ErrProtocol
		}
		records = body.Models
	}
	catalog := provider.ModelCatalog{Provider: provider.OpenAI, Auth: credential.Mode, Source: source,
		Models: make([]provider.ModelInfo, 0, len(records)), Native: data}
	seen := make(map[string]bool, len(records))
	for _, raw := range records {
		var info provider.ModelInfo
		switch credential.Mode {
		case provider.APIKey:
			info, err = c.publicModel(raw, credential.Mode)
		case provider.OAuth:
			info, err = c.codexModel(raw)
		}
		if err != nil {
			return provider.ModelCatalog{}, err
		}
		if strings.TrimSpace(info.Model) == "" || seen[info.Model] {
			return provider.ModelCatalog{}, ErrProtocol
		}
		seen[info.Model] = true
		catalog.Models = append(catalog.Models, info)
	}
	return catalog, nil
}

func (c *Client) codexModel(raw json.RawMessage) (provider.ModelInfo, error) {
	var body struct {
		Slug        string `json:"slug"`
		DisplayName string `json:"display_name"`
		Description string `json:"description"`
		Default     string `json:"default_reasoning_level"`
		Priority    *int   `json:"priority"`
		Visibility  string `json:"visibility"`
		Context     *int64 `json:"context_window"`
		MaxContext  *int64 `json:"max_context_window"`
		Effective   *int64 `json:"effective_context_window_percent"`
		Efforts     []struct {
			Effort string `json:"effort"`
		} `json:"supported_reasoning_levels"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return provider.ModelInfo{}, ErrProtocol
	}
	info := provider.ModelInfo{Provider: provider.OpenAI, Auth: provider.OAuth, RequestedModel: body.Slug,
		Model: body.Slug, Source: "openai.codex.models", Native: raw, Capabilities: raw,
		DisplayName: body.DisplayName, Description: body.Description, DefaultReasoningEffort: body.Default,
		Priority: body.Priority, Visibility: body.Visibility, ContextWindowTokens: body.Context,
		MaxContextWindowTokens: body.MaxContext, EffectiveInputPercent: body.Effective,
		Counting: c.TokenCounting(provider.OAuth)}
	if info.ContextWindowTokens == nil {
		info.ContextWindowTokens = body.MaxContext
	}
	if body.Efforts != nil {
		info.ReasoningEfforts = []string{}
		for _, choice := range body.Efforts {
			if choice.Effort == "" || (provider.Reasoning{Effort: choice.Effort}).Validate(provider.OpenAI, 0) != nil {
				return provider.ModelInfo{}, ErrProtocol
			}
			info.ReasoningEfforts = append(info.ReasoningEfforts, choice.Effort)
		}
	}
	return info, info.Validate()
}
