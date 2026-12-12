package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) FolderSkills(ctx context.Context, workspace string) (protocol.FolderSkills, error) {
	if err := (protocol.DraftKey{Workspace: workspace}).Validate(); err != nil {
		return protocol.FolderSkills{}, err
	}
	raw, err := c.call(ctx, http.MethodGet, "/v1/skills/folders?"+url.Values{"workspace": {workspace}}.Encode(), nil)
	if err != nil {
		return protocol.FolderSkills{}, err
	}
	return decodeFolderSkills(raw, workspace, "")
}

func (c *Client) DecideFolderSkills(ctx context.Context, workspace, decision string) (protocol.FolderSkills, error) {
	if err := (protocol.DraftKey{Workspace: workspace}).Validate(); err != nil {
		return protocol.FolderSkills{}, err
	}
	if decision != protocol.FolderSkillsAllowed && decision != protocol.FolderSkillsDeclined {
		return protocol.FolderSkills{}, fmt.Errorf("%w: a folder skills decision is allowed or declined", protocol.ErrInvalid)
	}
	body, err := json.Marshal(map[string]string{"workspace": workspace, "decision": decision})
	if err != nil {
		return protocol.FolderSkills{}, err
	}
	raw, err := c.call(ctx, http.MethodPost, "/v1/skills/folders", body)
	if err != nil {
		return protocol.FolderSkills{}, err
	}
	return decodeFolderSkills(raw, workspace, decision)
}

func decodeFolderSkills(raw json.RawMessage, workspace, decision string) (protocol.FolderSkills, error) {
	var status protocol.FolderSkills
	if err := json.Unmarshal(raw, &status); err != nil {
		return protocol.FolderSkills{}, fmt.Errorf("%w: folder skills status: %v", protocol.ErrProtocol, err)
	}
	if err := status.Validate(workspace); err != nil {
		return protocol.FolderSkills{}, err
	}
	if decision != "" && status.Decision != decision {
		return protocol.FolderSkills{}, fmt.Errorf("%w: the engine did not record the folder skills decision", protocol.ErrProtocol)
	}
	return status, nil
}
