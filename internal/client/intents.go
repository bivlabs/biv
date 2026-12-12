package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Intents(ctx context.Context, workspace string) ([]protocol.IntentRecord, error) {
	if !protocol.LabelWorkspace(workspace) {
		return nil, protocol.ErrInvalid
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/intents?"+url.Values{"workspace": {workspace}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var records []protocol.IntentRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, record := range records {
		if record.Change.Workspace != workspace || seen[record.Change.ID] {
			return nil, fmt.Errorf("%w: duplicate intent or different workspace", protocol.ErrProtocol)
		}
		seen[record.Change.ID] = true
	}
	return records, nil
}

func (c *Client) Intent(ctx context.Context, workspace, id string, revision uint64) (protocol.IntentRecord, error) {
	if !protocol.LabelWorkspace(workspace) || protocol.ValidateID(id) != nil {
		return protocol.IntentRecord{}, protocol.ErrInvalid
	}
	query := url.Values{"workspace": {workspace}, "revision": {strconv.FormatUint(revision, 10)}}
	data, err := c.call(ctx, http.MethodGet, "/v1/intents/"+url.PathEscape(id)+"?"+query.Encode(), nil)
	if err != nil {
		return protocol.IntentRecord{}, err
	}
	var record protocol.IntentRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return protocol.IntentRecord{}, err
	}
	if record.Change.Workspace != workspace || record.Change.ID != id || revision != 0 && record.Revision != revision {
		return protocol.IntentRecord{}, fmt.Errorf("%w: different intent scope or revision", protocol.ErrProtocol)
	}
	return record, nil
}

func (c *Client) ChangeIntent(ctx context.Context, input protocol.IntentChange) (protocol.IntentRecord, error) {
	if err := input.Validate(); err != nil {
		return protocol.IntentRecord{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.IntentRecord{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/intents", body)
	if err != nil {
		return protocol.IntentRecord{}, err
	}
	var record protocol.IntentRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return protocol.IntentRecord{}, err
	}
	var sent, received bytes.Buffer
	if err := json.Compact(&sent, input.Document); err != nil {
		return protocol.IntentRecord{}, err
	}
	if err := json.Compact(&received, record.Change.Document); err != nil {
		return protocol.IntentRecord{}, err
	}
	if record.Change.ID != input.ID || record.Change.Workspace != input.Workspace ||
		record.Change.RequestID != input.RequestID || record.Change.ExpectedRevision != input.ExpectedRevision ||
		!bytes.Equal(sent.Bytes(), received.Bytes()) {
		return protocol.IntentRecord{}, fmt.Errorf("%w: intent receipt differs from the submitted change", protocol.ErrProtocol)
	}
	return record, nil
}
