package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) AuthStatus(ctx context.Context) ([]protocol.AuthEntry, error) {
	data, err := c.call(ctx, http.MethodGet, "/v1/auth", nil)
	if err != nil {
		return nil, err
	}
	var entries []protocol.AuthEntry
	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("%w: auth status", protocol.ErrProtocol)
	}
	for _, entry := range entries {
		if protocol.ValidateAuthRoute(entry.Provider, entry.Mode) != nil ||
			entry.AffectedActiveWork != nil && *entry.AffectedActiveWork < 0 {
			return nil, fmt.Errorf("%w: auth status entry", protocol.ErrProtocol)
		}
	}
	return entries, nil
}

func (c *Client) SaveAPIKey(ctx context.Context, provider, requestID string, revision uint64, key []byte) (protocol.AuthReceipt, error) {
	defer clear(key)
	if protocol.ValidateAuthRoute(provider, "api-key") != nil || protocol.ValidateAuthID(requestID) != nil ||
		len(key) == 0 || len(key) > 16<<10 {
		return protocol.AuthReceipt{}, protocol.ErrAuthInput
	}
	for _, ch := range key {
		if ch < 33 || ch > 126 {
			return protocol.AuthReceipt{}, protocol.ErrAuthInput
		}
	}
	if err := c.authManagement(); err != nil {
		return protocol.AuthReceipt{}, err
	}
	metadata, err := json.Marshal(struct {
		protocol.AuthDelete
		Provider string `json:"provider"`
	}{protocol.AuthDelete{RequestID: requestID, ExpectedAuthRevision: revision}, provider})
	if err != nil {
		return protocol.AuthReceipt{}, protocol.ErrAuthInput
	}
	body := make([]byte, 0, len(metadata)+2*len(key)+64)
	body = append(body, metadata[:len(metadata)-1]...)
	body = append(body, `,"credential":{"mode":"api-key","access_token":"`...)
	for _, ch := range key {
		if ch == '"' || ch == '\\' {
			body = append(body, '\\')
		}
		body = append(body, ch)
	}
	body = append(body, '"', '}', '}')
	defer clear(body)
	data, err := c.call(ctx, http.MethodPost, "/v1/auth", body)
	defer clear(data)
	if err != nil {
		var failure *HTTPError
		if errors.As(err, &failure) {
			failure.Message = http.StatusText(failure.Status)
			if bytes.Contains([]byte(failure.Code), key) {
				failure.Code = ""
			}
		}
		if bytes.Contains([]byte(err.Error()), key) {
			return protocol.AuthReceipt{}, fmt.Errorf("%w: private auth response", protocol.ErrProtocol)
		}
		return protocol.AuthReceipt{}, err
	}
	receipt, err := decodeAuthReceipt(data, requestID)
	if err != nil {
		return protocol.AuthReceipt{}, err
	}
	if receipt.Operation != "set" || receipt.Snapshot.Provider != provider || receipt.Snapshot.Mode != "api-key" {
		return protocol.AuthReceipt{}, fmt.Errorf("%w: auth receipt route", protocol.ErrProtocol)
	}
	if bytes.Contains([]byte(receipt.Snapshot.BindingID), key) || bytes.Contains([]byte(receipt.Snapshot.AuthState), key) {
		return protocol.AuthReceipt{}, fmt.Errorf("%w: private auth response", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) DeleteAuth(ctx context.Context, provider, mode string, input protocol.AuthDelete) (protocol.AuthReceipt, error) {
	if protocol.ValidateAuthRoute(provider, mode) != nil || protocol.ValidateAuthID(input.RequestID) != nil {
		return protocol.AuthReceipt{}, protocol.ErrAuthInput
	}
	if err := c.authManagement(); err != nil {
		return protocol.AuthReceipt{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.AuthReceipt{}, protocol.ErrAuthInput
	}
	data, err := c.call(ctx, http.MethodDelete, "/v1/auth/"+provider+"/"+mode, body)
	if err != nil {
		return protocol.AuthReceipt{}, err
	}
	receipt, err := decodeAuthReceipt(data, input.RequestID)
	if err != nil {
		return protocol.AuthReceipt{}, err
	}
	if receipt.Operation != "delete" || receipt.Snapshot.Provider != provider || receipt.Snapshot.Mode != mode {
		return protocol.AuthReceipt{}, fmt.Errorf("%w: auth receipt route", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) AuthChange(ctx context.Context, requestID string) (protocol.AuthReceipt, error) {
	if protocol.ValidateAuthID(requestID) != nil {
		return protocol.AuthReceipt{}, protocol.ErrAuthInput
	}
	if err := c.authManagement(); err != nil {
		return protocol.AuthReceipt{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/auth/changes/"+requestID, nil)
	if err != nil {
		return protocol.AuthReceipt{}, err
	}
	return decodeAuthReceipt(data, requestID)
}
