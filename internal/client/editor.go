package client

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Editors(ctx context.Context, key protocol.DraftKey) ([]protocol.Editor, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	query := url.Values{"workspace": {key.Workspace}}
	if key.SessionID != "" {
		query.Set("session_id", key.SessionID)
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/editors?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var editors []protocol.Editor
	if err := json.Unmarshal(data, &editors); err != nil {
		return nil, err
	}
	for _, editor := range editors {
		if editor.Request.DraftKey != key || editor.Discarded || editor.Saved != nil {
			return nil, fmt.Errorf("%w: pending editor list includes a different scope or settled candidate", protocol.ErrProtocol)
		}
	}
	return editors, nil
}

func (c *Client) StartEditor(ctx context.Context, request protocol.EditorRequest) (protocol.Editor, error) {
	if err := request.Validate(); err != nil {
		return protocol.Editor{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.Editor{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/editors", body)
	if err != nil {
		return protocol.Editor{}, err
	}
	var editor protocol.Editor
	if err := json.Unmarshal(data, &editor); err != nil {
		return protocol.Editor{}, err
	}
	if !reflect.DeepEqual(editor.Request, request) || editor.Process == nil {
		return protocol.Editor{}, fmt.Errorf("%w: editor admission differs from request", protocol.ErrProtocol)
	}
	return editor, nil
}

func (c *Client) Editor(ctx context.Context, id string) (protocol.Editor, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.Editor{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/editors/"+id, nil)
	if err != nil {
		return protocol.Editor{}, err
	}
	var editor protocol.Editor
	if err := json.Unmarshal(data, &editor); err != nil {
		return protocol.Editor{}, err
	}
	if editor.ID != id {
		return protocol.Editor{}, fmt.Errorf("%w: editor ID differs", protocol.ErrProtocol)
	}
	return editor, nil
}

func (c *Client) FinishEditor(ctx context.Context, id string, key protocol.DraftKey, request protocol.EditorFinish) (protocol.EditorReceipt, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.EditorReceipt{}, err
	}
	if err := key.Validate(); err != nil {
		return protocol.EditorReceipt{}, err
	}
	if protocol.ValidateID(request.RequestID) != nil || !validDigest(request.ContentSHA256) || request.ExpectedRevision == math.MaxUint64 {
		return protocol.EditorReceipt{}, fmt.Errorf("%w: invalid editor finish identity, revision or hash", protocol.ErrInvalid)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.EditorReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/editors/"+id+"/finish", body)
	if err != nil {
		return protocol.EditorReceipt{}, err
	}
	var receipt protocol.EditorReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.EditorReceipt{}, err
	}
	if receipt.EditorID != id || receipt.RequestID != request.RequestID || receipt.Draft.DraftKey != key ||
		receipt.Draft.Revision != request.ExpectedRevision+1 {
		return protocol.EditorReceipt{}, fmt.Errorf("%w: editor receipt differs from request", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) DiscardEditor(ctx context.Context, id string) error {
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	_, err := c.call(ctx, http.MethodDelete, "/v1/editors/"+id, nil)
	return err
}
