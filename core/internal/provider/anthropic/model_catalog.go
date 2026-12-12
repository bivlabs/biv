package anthropic

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (c *Client) ModelCatalog(ctx context.Context, credential provider.Credential) (provider.ModelCatalog, error) {
	catalog := provider.ModelCatalog{Provider: provider.Anthropic, Auth: credential.Mode,
		Source: "anthropic.models.list", Models: []provider.ModelInfo{}}
	var pages []json.RawMessage
	seen := make(map[string]bool)
	after, totalBytes := "", 0
	for {
		req, err := newJSONRequest(ctx, credential, "https://api.anthropic.com/v1/models", nil, false, false)
		if err != nil {
			return provider.ModelCatalog{}, err
		}
		req.Method = http.MethodGet
		query := req.URL.Query()
		if after != "" {
			query.Set("after_id", after)
		}
		req.URL.RawQuery = query.Encode()
		data, err := c.readModels(req)
		if err != nil {
			return provider.ModelCatalog{}, err
		}
		totalBytes += len(data)
		if totalBytes > 4<<20 {
			return provider.ModelCatalog{}, errProtocol
		}
		var page struct {
			Data    []json.RawMessage `json:"data"`
			HasMore *bool             `json:"has_more"`
			FirstID string            `json:"first_id"`
			LastID  string            `json:"last_id"`
		}
		if json.Unmarshal(data, &page) != nil || page.Data == nil || page.HasMore == nil {
			return provider.ModelCatalog{}, errProtocol
		}
		first, last := "", ""
		for _, raw := range page.Data {
			info, err := c.modelInfo(raw, credential.Mode)
			if err != nil {
				return provider.ModelCatalog{}, err
			}
			if strings.TrimSpace(info.Model) == "" || seen[info.Model] {
				return provider.ModelCatalog{}, errProtocol
			}
			seen[info.Model] = true
			if first == "" {
				first = info.Model
			}
			last = info.Model
			catalog.Models = append(catalog.Models, info)
		}
		if page.FirstID != "" && page.FirstID != first || page.LastID != "" && page.LastID != last {
			return provider.ModelCatalog{}, errProtocol
		}
		pages = append(pages, data)
		if !*page.HasMore {
			break
		}
		if last == "" || page.LastID != last || page.LastID == after {
			return provider.ModelCatalog{}, errProtocol
		}
		after = page.LastID
	}
	native, err := json.Marshal(pages)
	if err != nil {
		return provider.ModelCatalog{}, errProtocol
	}
	catalog.Native = native
	return catalog, nil
}
