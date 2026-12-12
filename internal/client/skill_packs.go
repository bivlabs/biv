package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SkillPacks(ctx context.Context) ([]string, error) {
	raw, err := c.call(ctx, http.MethodGet, "/v1/skills/packs", nil)
	if err != nil {
		return nil, err
	}
	return decodePacks(raw)
}

func (c *Client) ChangeSkillPack(ctx context.Context, action, path string) ([]string, error) {
	if action != "add" && action != "remove" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%w: a pack change is add or remove with an exact absolute path", protocol.ErrInvalid)
	}
	body, err := json.Marshal(map[string]string{"action": action, "path": path})
	if err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, http.MethodPost, "/v1/skills/packs", body)
	if err != nil {
		return nil, err
	}
	return decodePacks(raw)
}

func decodePacks(raw json.RawMessage) ([]string, error) {
	var list struct {
		Packs []string `json:"packs"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%w: skill packs: %v", protocol.ErrProtocol, err)
	}
	return list.Packs, nil
}
