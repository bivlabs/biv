package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) CheckSkills(ctx context.Context, workspace, scope string, selected []protocol.SkillRef) (protocol.SkillCheckReport, error) {
	if c.management {
		return protocol.SkillCheckReport{}, ErrManagement
	}
	if err := protocol.ValidateSkillCheck(workspace, scope, selected); err != nil {
		return protocol.SkillCheckReport{}, err
	}
	query := url.Values{"workspace": {workspace}, "scope": {scope}}
	if len(selected) > 0 {
		refs, err := json.Marshal(selected)
		if err != nil {
			return protocol.SkillCheckReport{}, err
		}
		query.Set("selected", string(refs))
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/skills/check?"+query.Encode(), nil)
	if err != nil {
		return protocol.SkillCheckReport{}, err
	}
	var report protocol.SkillCheckReport
	if err := json.Unmarshal(data, &report); err != nil {
		return protocol.SkillCheckReport{}, err
	}
	if err := report.ValidateFor(workspace, scope, selected); err != nil {
		return protocol.SkillCheckReport{}, err
	}
	return report, nil
}

func (c *Client) ReloadSkills(ctx context.Context, input protocol.SkillReloadRequest) (protocol.SkillReloadReceipt, error) {
	if !c.management {
		return protocol.SkillReloadReceipt{}, ErrManagement
	}
	if err := input.Validate(); err != nil {
		return protocol.SkillReloadReceipt{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.SkillReloadReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/skills/reload", body)
	if err != nil {
		return protocol.SkillReloadReceipt{}, err
	}
	var receipt protocol.SkillReloadReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.SkillReloadReceipt{}, err
	}
	if receipt.Workspace != input.Workspace || receipt.RequestID != input.RequestID || receipt.Revision != input.ExpectedRevision+1 {
		return protocol.SkillReloadReceipt{}, fmt.Errorf("%w: skill reload receipt differs from request", protocol.ErrProtocol)
	}
	return receipt, nil
}
