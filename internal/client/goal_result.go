package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) GoalActivity(ctx context.Context, id string) (protocol.GoalActivity, error) {
	if err := protocol.ValidateID(id); err != nil {
		return protocol.GoalActivity{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/goals/"+id+"/activity", nil)
	if err != nil {
		return protocol.GoalActivity{}, err
	}
	var activity protocol.GoalActivity
	if err := json.Unmarshal(data, &activity); err != nil {
		return protocol.GoalActivity{}, err
	}
	if activity.Goal.ID != id {
		return protocol.GoalActivity{}, fmt.Errorf("%w: goal activity changed identity", protocol.ErrProtocol)
	}
	return activity, nil
}

func (c *Client) GoalResult(ctx context.Context, id string) (protocol.GoalResult, error) {
	result, err := c.goalResult(ctx, id)
	switch result.Activity.Goal.State {
	case "complete", "stopped", "incomplete":
		if err == nil {
			result.Inbox = c.goalInbox(ctx, result)
		}
	}
	return result, err
}

func (c *Client) goalResult(ctx context.Context, id string) (protocol.GoalResult, error) {
	activity, err := c.GoalActivity(ctx, id)
	if err != nil {
		return protocol.GoalResult{}, err
	}
	result := protocol.GoalResult{Version: 1, Activity: activity, Proposals: []protocol.GoalProposal{}}
	g := activity.Goal.Goal
	result.Memory = g.Memory
	for _, run := range activity.Runs {
		if g.Memory != nil && (run.ID == g.Memory.ReflectionRunID ||
			run.OperationID == g.Memory.ReflectionOperationID) {
			continue
		}
		if run.FinalReply == nil {
			continue
		}
		event, err := c.goalSourceEvent(ctx, *run.FinalReply)
		if err != nil {
			return result, err
		}
		_, text, err := goalFinalReply([]protocol.Event{event})
		if err != nil {
			return result, err
		}
		items, found, err := protocol.ParseProposals(text)
		if err != nil {
			return result, err
		}
		if found {
			result.Proposals = append(result.Proposals, protocol.GoalProposal{Source: event, Items: items})
		}
	}
	if g.State != "complete" {
		return result, nil
	}
	var cp protocol.GoalCheckpoint
	if err := protocol.DecodeGoalJSON(g.Checkpoint, &cp); err != nil {
		return result, err
	}
	if result.Memory == nil {
		result.Memory = cp.Memory
	}
	comparison, err := c.goalComparison(ctx, g, cp)
	if err != nil || !goalAccepted(comparison) {
		return result, fmt.Errorf("%w: completed goal has no successful bound comparison: %v", protocol.ErrProtocol, err)
	}
	var raw json.RawMessage
	if g.LastResult != nil && g.LastResult.Kind == "finish" {
		raw = g.LastResult.Receipt
	} else if g.Operation != nil && g.Operation.Kind == "finish" {
		raw = g.Operation.Payload
	} else if g.Completion != nil && g.Completion.PolicySHA256 == g.Policy.SHA256 {
		raw = goalRaw(g.Completion.Finish)
	}
	var finish protocol.GoalFinishOperation
	if json.Unmarshal(raw, &finish) != nil || finish.ComparisonRunID != cp.Comparison || cp.Build == nil || finish.RunID != cp.Build.RunID {
		return result, fmt.Errorf("%w: completed goal lost its original finish receipt", protocol.ErrProtocol)
	}
	events, err := c.intentSubjectPrefix(ctx, protocol.IntentEvidenceRef{RunID: finish.RunID, Sequence: finish.AcceptanceSequence})
	if err != nil {
		return result, err
	}
	acceptance := events[len(events)-1]
	if err := c.goalAcceptance(ctx, g, cp, goalEventRef(acceptance)); err != nil {
		return result, err
	}
	result.Proposals = append(result.Proposals, goalReportedProposals(comparison, cp.Checks)...)
	result.Comparison, result.Acceptance = &comparison, &acceptance
	return result, nil
}

func (c *Client) goalSourceEvent(ctx context.Context, ref protocol.GoalReceiptReference) (protocol.Event, error) {
	if protocol.ValidateID(ref.RunID) != nil || ref.Sequence == 0 || !protocol.GoalDigest(ref.SHA256) {
		return protocol.Event{}, fmt.Errorf("%w: invalid goal source reference", protocol.ErrProtocol)
	}
	end := errors.New("goal source consumed")
	var event protocol.Event
	_, err := c.Events(ctx, ref.RunID, ref.Sequence-1, func(value protocol.Event) error {
		event = value
		return end
	})
	if !errors.Is(err, end) || goalEventRef(event) != ref {
		return protocol.Event{}, errors.Join(fmt.Errorf("%w: goal source differs from its original event", protocol.ErrProtocol), err)
	}
	return event, nil
}
