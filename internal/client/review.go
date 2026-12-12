package client

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Review(ctx context.Context, id string, request protocol.ReviewRequest) (protocol.Event, error) {
	if err := request.Validate(id); err != nil {
		return protocol.Event{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+id+"/reviews", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	var fields struct {
		Review *struct {
			RequestID        string `json:"request_id"`
			BaselineSequence uint64 `json:"baseline_sequence"`
			Target           struct {
				Complete bool   `json:"complete"`
				SHA256   string `json:"sha256"`
			} `json:"target"`
			Checks []struct {
				Reference protocol.CheckRef `json:"reference"`
			} `json:"checks"`
		} `json:"review"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return protocol.Event{}, fmt.Errorf("%w: review: %v", protocol.ErrProtocol, err)
	}
	r := fields.Review
	if event.RunID != id || event.Kind != "review_created" || r == nil ||
		r.RequestID != request.RequestID || r.BaselineSequence == 0 || r.BaselineSequence >= event.Sequence ||
		r.Target.Complete && !validDigest(r.Target.SHA256) || len(r.Checks) != len(request.Checks) {
		return protocol.Event{}, fmt.Errorf("%w: review receipt differs from request", protocol.ErrProtocol)
	}
	seen := make(map[protocol.CheckRef]bool)
	for _, check := range r.Checks {
		if check.Reference.Sequence >= event.Sequence || seen[check.Reference] {
			return protocol.Event{}, fmt.Errorf("%w: invalid review check reference", protocol.ErrProtocol)
		}
		seen[check.Reference] = true
	}
	for _, check := range request.Checks {
		if !seen[check] {
			return protocol.Event{}, fmt.Errorf("%w: review selected different checks", protocol.ErrProtocol)
		}
	}
	return event, nil
}

func (c *Client) Accept(ctx context.Context, id string, request protocol.AcceptanceRequest) (protocol.Event, error) {
	if err := request.Validate(id); err != nil {
		return protocol.Event{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+id+"/acceptances", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	var fields struct {
		Acceptance *struct {
			protocol.AcceptanceRequest
			TargetSHA256  string `json:"target_sha256"`
			Source        string `json:"source"`
			HumanIdentity string `json:"human_identity"`
		} `json:"acceptance"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return protocol.Event{}, fmt.Errorf("%w: acceptance: %v", protocol.ErrProtocol, err)
	}
	a := fields.Acceptance
	if event.RunID != id || event.Kind != "acceptance_recorded" || a == nil ||
		a.AcceptanceRequest != request || a.ReviewSequence >= event.Sequence || !validDigest(a.TargetSHA256) ||
		a.Source != "local_api" || a.HumanIdentity != "unverified" {
		return protocol.Event{}, fmt.Errorf("%w: acceptance receipt differs from request", protocol.ErrProtocol)
	}
	return event, nil
}

func validDigest(value string) bool {
	data, err := hex.DecodeString(value)
	return err == nil && len(data) == 32
}
