package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) PendingApprovals(ctx context.Context, id string) ([]protocol.Approval, error) {
	if err := protocol.ValidateID(id); err != nil {
		return nil, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/runs/"+id+"/approvals", nil)
	if err != nil {
		return nil, err
	}
	var approvals []protocol.Approval
	if err := json.Unmarshal(data, &approvals); err != nil {
		return nil, err
	}
	if len(approvals) > 1 {
		return nil, fmt.Errorf("%w: sequential run has multiple pending actions", protocol.ErrProtocol)
	}
	for _, approval := range approvals {
		if approval.RunID != id || (approval.State != "pending" && approval.State != "expired") {
			return nil, fmt.Errorf("%w: pending approval belongs to another run or is already decided", protocol.ErrProtocol)
		}
	}
	return approvals, nil
}

func (c *Client) DecideApproval(ctx context.Context, id string, decision protocol.ApprovalDecision) (protocol.Event, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.Event{}, err
	}
	if err := decision.Validate(); err != nil {
		return protocol.Event{}, err
	}
	body, err := json.Marshal(decision)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+id+"/approvals", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	recorded, err := protocol.DecodeApprovalDecision(event)
	if err != nil {
		return protocol.Event{}, err
	}
	if event.RunID != id || recorded != decision {
		return protocol.Event{}, fmt.Errorf("%w: approval receipt differs from submitted decision", protocol.ErrProtocol)
	}
	return event, nil
}
