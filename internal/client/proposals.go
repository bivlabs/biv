package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ProposalReports(ctx context.Context, id string) ([]protocol.Event, error) {
	if err := protocol.ValidateID(id); err != nil {
		return nil, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(id)+"/proposals", nil)
	if err != nil {
		return nil, err
	}
	var events []protocol.Event
	if err := json.Unmarshal(data, &events); err != nil {
		return nil, err
	}
	var previous uint64
	sources := map[uint64]bool{}
	for _, event := range events {
		report, err := protocol.DecodeProposalReport(event)
		if err != nil || event.RunID != id || event.Sequence <= previous || sources[report.SourceSequence] {
			return nil, fmt.Errorf("%w: substituted or repeated proposal report", protocol.ErrProtocol)
		}
		previous = event.Sequence
		sources[report.SourceSequence] = true
	}
	return events, nil
}

func (c *Client) RecordProposals(ctx context.Context, id string, input protocol.ProposalReport) (protocol.Event, error) {
	if protocol.ValidateID(id) != nil || input.Validate() != nil {
		return protocol.Event{}, protocol.ErrInvalid
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.Event{}, err
	}
	if len(body) > 192<<10 {
		return protocol.Event{}, fmt.Errorf("%w: proposal request exceeds 192 KiB", protocol.ErrInvalid)
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(id)+"/proposals", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	recorded, err := protocol.DecodeProposalReport(event)
	if err != nil || event.RunID != id || !reflect.DeepEqual(recorded, input) {
		return protocol.Event{}, fmt.Errorf("%w: proposal receipt differs from the submitted report", protocol.ErrProtocol)
	}
	return event, nil
}
