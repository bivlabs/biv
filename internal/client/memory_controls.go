package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SubmitMemoryMode(ctx context.Context, request protocol.Request) (protocol.Run, error) {
	if request.SessionID != "" || !request.MemoryMode.Valid() || request.MemoryExtraction != nil {
		return protocol.Run{}, fmt.Errorf("%w: explicit initial memory mode requires a new conversation", protocol.ErrInvalid)
	}
	return c.Submit(ctx, request)
}

func checkMemoryAdmission(run protocol.Run, request protocol.Request) error {
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	var recorded struct {
		SessionID string           `json:"session_id"`
		Request   protocol.Request `json:"request"`
	}
	if err := json.Unmarshal(data, &recorded); err != nil {
		return fmt.Errorf("%w: %w", protocol.ErrProtocol, err)
	}
	r := recorded.Request
	if recorded.SessionID != run.ID || r.RequestID != request.RequestID || r.Workspace != request.Workspace ||
		r.SessionID != request.SessionID || r.Mode != request.Mode || r.MemoryMode != request.MemoryMode || r.MemoryScope != request.MemoryScope ||
		r.AllowMemoryWrite != request.AllowMemoryWrite || r.AllowWrite != request.AllowWrite || r.AllowExec != request.AllowExec ||
		(r.MemoryExtraction == nil) != (request.MemoryExtraction == nil) {
		return fmt.Errorf("%w: run receipt changed memory policy, identity or grants", protocol.ErrProtocol)
	}
	if m := request.MemoryExtraction; m != nil && (r.MemoryExtraction.SessionID != m.SessionID || !slices.Equal(r.MemoryExtraction.Sources, m.Sources) ||
		r.Prompt != request.Prompt || r.Instructions != request.Instructions || r.Validate() != nil) {
		return fmt.Errorf("%w: run receipt changed the marked extraction", protocol.ErrProtocol)
	}
	return nil
}

func (c *Client) MemoryControls(ctx context.Context, workspace, session string) (protocol.MemoryControl, error) {
	if err := (protocol.MemoryKey{Scope: "workspace", Workspace: workspace, ID: session}).Validate(); err != nil {
		return protocol.MemoryControl{}, err
	}
	query := url.Values{"workspace": {workspace}, "session_id": {session}}
	data, err := c.call(ctx, http.MethodGet, "/v1/memory/controls?"+query.Encode(), nil)
	if err != nil {
		return protocol.MemoryControl{}, err
	}
	var receipt protocol.MemoryControl
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.MemoryControl{}, err
	}
	if receipt.Workspace != workspace || receipt.SessionID != session || receipt.RequestID != "" {
		return protocol.MemoryControl{}, fmt.Errorf("%w: memory observation differs from lookup", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) ChangeMemoryControls(ctx context.Context, change protocol.MemoryControlChange) (protocol.MemoryControl, error) {
	if err := change.Validate(); err != nil {
		return protocol.MemoryControl{}, err
	}
	body, err := json.Marshal(change)
	if err != nil {
		return protocol.MemoryControl{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/controls", body)
	if err != nil {
		return protocol.MemoryControl{}, err
	}
	var receipt protocol.MemoryControl
	if err := json.Unmarshal(data, &receipt); err != nil {
		return protocol.MemoryControl{}, err
	}
	if receipt.Workspace != change.Workspace || receipt.SessionID != change.SessionID || receipt.Mode != change.Mode ||
		receipt.RequestID != change.RequestID || receipt.ExpectedRevision == nil || *receipt.ExpectedRevision != change.ExpectedRevision {
		return protocol.MemoryControl{}, fmt.Errorf("%w: memory receipt differs from requested change", protocol.ErrProtocol)
	}
	return receipt, nil
}

func (c *Client) MemorySourceEligibility(ctx context.Context, q protocol.MemoryEligibilityRequest) (protocol.MemoryEligibility, error) {
	if err := q.Validate(); err != nil {
		return protocol.MemoryEligibility{}, err
	}
	body, err := json.Marshal(q)
	if err != nil {
		return protocol.MemoryEligibility{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/sources/eligibility", body)
	if err != nil {
		return protocol.MemoryEligibility{}, err
	}
	var result protocol.MemoryEligibility
	if err := json.Unmarshal(data, &result); err != nil {
		return protocol.MemoryEligibility{}, err
	}
	if result.Workspace != q.Workspace || result.SessionID != q.SessionID || len(result.Sources) != len(q.Sources) {
		return protocol.MemoryEligibility{}, fmt.Errorf("%w: eligibility names another source set", protocol.ErrProtocol)
	}
	for i, row := range result.Sources {
		if row.MemorySourceRef != q.Sources[i] {
			return protocol.MemoryEligibility{}, fmt.Errorf("%w: eligibility row %d differs from source", protocol.ErrProtocol, i)
		}
	}
	return result, nil
}
