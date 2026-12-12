package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Skills(ctx context.Context, workspace, scope string) ([]protocol.Skill, error) {
	if err := (protocol.DraftKey{Workspace: workspace}).Validate(); err != nil {
		return nil, err
	}
	if scope != "" && scope != "all" && !protocol.SkillScope(scope) {
		return nil, protocol.ErrInvalid
	}
	query := url.Values{"workspace": {workspace}, "scope": {scope}}
	data, err := c.call(ctx, http.MethodGet, "/v1/skills?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var entries []protocol.Skill
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, entry := range entries {
		key := entry.Scope + "/" + entry.ID
		if seen[key] || scope != "" && scope != "all" && entry.Scope != scope {
			return nil, fmt.Errorf("%w: duplicate or wrong-scope skill", protocol.ErrProtocol)
		}
		seen[key] = true
	}
	return entries, nil
}

func (c *Client) Skill(ctx context.Context, workspace, scope, id string) (protocol.Skill, error) {
	if err := (protocol.DraftKey{Workspace: workspace}).Validate(); err != nil {
		return protocol.Skill{}, err
	}
	if !protocol.SkillScope(scope) || id == "" || id == "." || id == ".." {
		return protocol.Skill{}, protocol.ErrInvalid
	}
	query := url.Values{"workspace": {workspace}}
	data, err := c.call(ctx, http.MethodGet, "/v1/skills/"+url.PathEscape(scope)+"/"+url.PathEscape(id)+"?"+query.Encode(), nil)
	if err != nil {
		return protocol.Skill{}, err
	}
	var document protocol.Skill
	if err := json.Unmarshal(data, &document); err != nil {
		return protocol.Skill{}, err
	}
	if document.Scope != scope || document.ID != id || !document.Available || document.Content == nil {
		return protocol.Skill{}, fmt.Errorf("%w: skill document differs from request", protocol.ErrProtocol)
	}
	return document, nil
}
