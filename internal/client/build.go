package client

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) SubmitFromPlan(ctx context.Context, request protocol.Request, sourceID string) (protocol.Run, error) {
	build, err := c.PrepareFromPlan(ctx, request, sourceID)
	if err != nil {
		return protocol.Run{}, err
	}
	if build.MemoryScope != "" && build.MemoryGate == nil {
		build.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	}
	return c.Submit(ctx, build)
}

func (c *Client) PrepareFromPlan(ctx context.Context, request protocol.Request, sourceID string) (protocol.Request, error) {
	if err := request.Validate(); err != nil {
		return protocol.Request{}, err
	}
	if request.Mode != "work" || request.SourceRunID != "" {
		return protocol.Request{}, fmt.Errorf("%w: from-plan requires a Work request without another source reference", protocol.ErrInvalid)
	}
	origin, err := c.Plan(ctx, sourceID)
	if err != nil {
		return protocol.Request{}, err
	}
	if ready := origin.Plan.Readiness; ready != nil && !ready.Ready {
		return protocol.Request{}, fmt.Errorf("%w: plan is not ready for implementation: %s", protocol.ErrPlan, ready.Basis)
	}
	data, err := json.Marshal(origin.Run)
	if err != nil {
		return protocol.Request{}, err
	}
	var header struct {
		Request struct {
			Workspace string `json:"workspace"`
		} `json:"request"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return protocol.Request{}, fmt.Errorf("%w: source workspace: %v", protocol.ErrProtocol, err)
	}
	if filepath.Clean(header.Request.Workspace) != filepath.Clean(request.Workspace) {
		return protocol.Request{}, fmt.Errorf("%w: plan belongs to a different workspace; select its workspace explicitly", protocol.ErrInvalid)
	}
	build := request
	var source struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(goalRaw(origin.Source), &source); err != nil {
		return protocol.Request{}, err
	}
	if strings.Contains(source.Message.Content, protocol.GraphEvidenceFence) || request.Evidence != nil && request.Evidence.GraphPlan != nil {
		build.Evidence, err = planEvidence(source.Message.Content, request.Evidence)
		if err != nil {
			return protocol.Request{}, err
		}
	}
	work, err := protocol.WorkInstructions(origin.Plan.Work)
	if err != nil {
		return protocol.Request{}, err
	}
	build.Instructions += work + protocol.PlanReferenceInstruction
	build.SourceRunID, build.SourceSequence = origin.Run.ID, origin.Source.Sequence
	build.ReuseReads = true
	build.SourceContext = true
	return build, nil
}
