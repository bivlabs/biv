package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (c *Client) DescribeModel(ctx context.Context, model string, credential provider.Credential) (provider.ModelInfo, error) {
	if credential.Mode == provider.OAuth {
		catalog, err := c.ModelCatalog(ctx, credential)
		if err != nil {
			return provider.ModelInfo{}, err
		}
		for _, info := range catalog.Models {
			if info.Model == model {
				info.Native = selectedEnvelope(catalog.Native, model)
				return info, nil
			}
		}
		return provider.ModelInfo{}, fmt.Errorf("%w: selected model is absent from the subscription catalog", provider.ErrModelUnavailable)
	}
	data, err := c.readModels(ctx, "https://api.openai.com/v1/models/"+url.PathEscape(model), credential)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	info, err := c.publicModel(data, credential.Mode)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	info.RequestedModel, info.Source = model, "openai.models.retrieve"
	return info, info.Validate()
}

func selectedEnvelope(native json.RawMessage, model string) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(native))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return native
	}
	var out bytes.Buffer
	out.WriteByte('{')
	selected := false
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		var value json.RawMessage
		if err != nil || !ok || decoder.Decode(&value) != nil {
			return native
		}
		if key == "models" {
			if value, ok = selectedEntry(value, model); !ok {
				return native
			}
			selected = true
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		name, _ := json.Marshal(key)
		out.Write(name)
		out.WriteByte(':')
		out.Write(value)
	}
	if !selected {
		return native
	}
	out.WriteByte('}')
	return out.Bytes()
}

func selectedEntry(models json.RawMessage, model string) (json.RawMessage, bool) {
	var entries []json.RawMessage
	if json.Unmarshal(models, &entries) != nil {
		return nil, false
	}
	for _, entry := range entries {
		var named struct {
			Slug string `json:"slug"`
		}
		if json.Unmarshal(entry, &named) == nil && named.Slug == model {
			return append(append(json.RawMessage{'['}, entry...), ']'), true
		}
	}
	return nil, false
}

func (c *Client) readModels(ctx context.Context, endpoint string, credential provider.Credential) ([]byte, error) {
	if credential.AccessToken == "" || credential.Mode == provider.OAuth && credential.AccountID == "" {
		return nil, provider.ErrCredentials
	}
	if credential.Mode != provider.APIKey && credential.Mode != provider.OAuth {
		return nil, provider.ErrInvalidInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, provider.ErrInvalidInput
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential.AccessToken)
	if credential.Mode == provider.OAuth {
		req.Header.Set("ChatGPT-Account-Id", credential.AccountID)
		req.Header.Set("originator", originator)
	}
	resp, err := c.send(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(data) > 4<<20 {
		return nil, ErrProtocol
	}
	return data, nil
}

func (c *Client) publicModel(data json.RawMessage, mode provider.AuthMode) (provider.ModelInfo, error) {
	var body struct {
		ID     string `json:"id"`
		Object string `json:"object"`
	}
	if json.Unmarshal(data, &body) != nil || body.Object != "model" {
		return provider.ModelInfo{}, ErrProtocol
	}
	info := provider.ModelInfo{Provider: provider.OpenAI, Auth: mode, RequestedModel: body.ID,
		Model: body.ID, Source: "openai.models.list", Native: data, Counting: c.TokenCounting(mode)}
	return info, info.Validate()
}
