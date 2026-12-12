package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Plan(ctx context.Context, id string) (protocol.PlanReceipt, error) {
	run, err := c.Snapshot(ctx, id)
	if err != nil {
		return protocol.PlanReceipt{}, err
	}
	if run.State != protocol.Completed {
		return protocol.PlanReceipt{}, fmt.Errorf("%w: run is %s: %s", protocol.ErrPlan, run.State, run.Error)
	}
	data, err := json.Marshal(run)
	if err != nil {
		return protocol.PlanReceipt{}, err
	}
	var header struct {
		Request protocol.Request `json:"request"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return protocol.PlanReceipt{}, fmt.Errorf("%w: plan source request: %v", protocol.ErrProtocol, err)
	}
	if header.Request.Mode != "plan" {
		return protocol.PlanReceipt{}, fmt.Errorf("%w: source must be a Plan run", protocol.ErrPlan)
	}
	var source protocol.Event
	var content string
	var hasToolCalls bool
	events, err := c.intentSubjectPrefix(ctx, protocol.IntentEvidenceRef{RunID: id, Sequence: run.Sequence})
	if err != nil {
		return protocol.PlanReceipt{}, err
	}
	for _, event := range events {
		if event.Kind != "message" {
			continue
		}
		data, err := json.Marshal(event)
		if err != nil {
			return protocol.PlanReceipt{}, err
		}
		var payload struct {
			Message struct {
				Role      string            `json:"role"`
				Content   string            `json:"content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return protocol.PlanReceipt{}, fmt.Errorf("%w: plan source message: %v", protocol.ErrProtocol, err)
		}
		if payload.Message.Role == "assistant" {
			source, content = event, payload.Message.Content
			hasToolCalls = len(payload.Message.ToolCalls) != 0
		}
	}
	if source.Sequence == 0 || hasToolCalls {
		return protocol.PlanReceipt{}, fmt.Errorf("%w: missing final assistant reply", protocol.ErrPlan)
	}
	plan, err := protocol.ParsePlan(content)
	if err != nil {
		return protocol.PlanReceipt{}, err
	}
	if strings.Contains(header.Request.Instructions, protocol.GraphEvidenceFence) {
		scope := protocol.EvidenceScope{Paths: []string{"."}}
		if header.Request.Evidence != nil {
			scope = *header.Request.Evidence
		}
		evidence, err := protocol.ParseGraphEvidence(content, scope)
		if err != nil || evidence == nil {
			return protocol.PlanReceipt{}, fmt.Errorf("%w: verification scope is missing or invalid: %v", protocol.ErrPlan, err)
		}
	}
	return protocol.PlanReceipt{Run: run, Source: source, Plan: plan}, nil
}

func planEvidence(text string, selected *protocol.EvidenceScope) (*protocol.EvidenceScope, error) {
	scope := protocol.EvidenceScope{Paths: []string{"."}}
	if selected != nil {
		scope = *selected
	}
	plan, err := protocol.ParseGraphEvidence(text, scope)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return selected, nil
	}
	if selected != nil && selected.GraphPlan != nil {
		plan.AnchorCeiling = selected.GraphPlan.AnchorCeiling
	}
	scope.GraphPlan = plan
	return &scope, nil
}
