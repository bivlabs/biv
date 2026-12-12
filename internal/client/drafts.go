package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Draft(ctx context.Context, key protocol.DraftKey) (protocol.Draft, error) {
	if err := key.Validate(); err != nil {
		return protocol.Draft{}, err
	}
	query := url.Values{"workspace": {key.Workspace}}
	if key.SessionID != "" {
		query.Set("session_id", key.SessionID)
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/drafts?"+query.Encode(), nil)
	if err != nil {
		return protocol.Draft{}, err
	}
	var draft protocol.Draft
	if err := json.Unmarshal(data, &draft); err != nil {
		return protocol.Draft{}, err
	}
	if draft.DraftKey != key {
		return protocol.Draft{}, fmt.Errorf("%w: draft belongs to another workspace or session", protocol.ErrProtocol)
	}
	return draft, nil
}

func (c *Client) SaveDraft(ctx context.Context, change protocol.DraftChange) (protocol.DraftReceipt, error) {
	if err := change.Validate(); err != nil {
		return protocol.DraftReceipt{}, err
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.DraftReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodPut, "/v1/drafts", body)
	if err != nil {
		return protocol.DraftReceipt{}, err
	}
	var receipt protocol.DraftReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.DraftReceipt{}, err
	}
	if receipt.DraftKey != change.DraftKey || receipt.RequestID != change.RequestID ||
		receipt.Revision != change.ExpectedRevision+1 {
		return protocol.DraftReceipt{}, fmt.Errorf("%w: draft receipt differs from the submitted change", protocol.ErrProtocol)
	}
	return receipt, nil
}
