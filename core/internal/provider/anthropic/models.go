package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (c *Client) DescribeModel(ctx context.Context, model string, credential provider.Credential) (provider.ModelInfo, error) {
	req, err := newJSONRequest(ctx, credential, "https://api.anthropic.com/v1/models/"+url.PathEscape(model), nil, false, false)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	req.Method = http.MethodGet
	data, err := c.readModels(req)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	info, err := c.modelInfo(data, credential.Mode)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	info.RequestedModel, info.Source = model, "anthropic.models.retrieve"
	return info, info.Validate()
}

func (c *Client) readModels(req *http.Request) ([]byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		return nil, errTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, messageError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if req.Context().Err() != nil {
		return nil, req.Context().Err()
	}
	if err != nil || len(data) > 4<<20 {
		return nil, errProtocol
	}
	return data, nil
}

func (c *Client) modelInfo(data json.RawMessage, mode provider.AuthMode) (provider.ModelInfo, error) {
	var body struct {
		ID           string          `json:"id"`
		Type         string          `json:"type"`
		DisplayName  string          `json:"display_name"`
		Description  string          `json:"description"`
		Input        *int64          `json:"max_input_tokens"`
		Output       *int64          `json:"max_tokens"`
		Lifecycle    string          `json:"lifecycle"`
		Capabilities json.RawMessage `json:"capabilities"`
	}
	if json.Unmarshal(data, &body) != nil || body.Type != "model" {
		return provider.ModelInfo{}, errProtocol
	}
	info := provider.ModelInfo{Provider: provider.Anthropic, Auth: mode, RequestedModel: body.ID,
		Model: body.ID, Source: "anthropic.models.list", ContextWindowTokens: body.Input,
		MaxContextWindowTokens: body.Input, MaxOutputTokens: body.Output, Lifecycle: body.Lifecycle,
		DisplayName: body.DisplayName, Description: body.Description,
		Capabilities: body.Capabilities, Native: data, Counting: c.TokenCounting(mode)}
	var capabilities struct {
		Effort   json.RawMessage `json:"effort"`
		Thinking struct {
			Types json.RawMessage `json:"types"`
		} `json:"thinking"`
	}
	if len(body.Capabilities) != 0 && json.Unmarshal(body.Capabilities, &capabilities) != nil {
		return provider.ModelInfo{}, errProtocol
	}
	info.ReasoningEfforts = advertisedChoices(capabilities.Effort, []string{"low", "medium", "high", "xhigh", "max"})
	info.ThinkingTypes = advertisedChoices(capabilities.Thinking.Types, []string{"adaptive", "enabled", "disabled", "between_tools"})
	if err := info.Validate(); err != nil {
		return provider.ModelInfo{}, err
	}
	return info, nil
}

func advertisedChoices(raw json.RawMessage, names []string) []string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var supported *bool
	if json.Unmarshal(fields["supported"], &supported) == nil && supported != nil && !*supported {
		return []string{}
	}
	var choices []string
	for _, name := range names {
		var leaf struct {
			Supported *bool `json:"supported"`
		}
		if json.Unmarshal(fields[name], &leaf) == nil && leaf.Supported != nil {
			if choices == nil {
				choices = []string{}
			}
			if *leaf.Supported {
				choices = append(choices, name)
			}
		}
	}
	return choices
}
