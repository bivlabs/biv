package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

const goalWorkerBudget = 100_000

var goalFreshSlots = []string{"review", "consult", "visual-check"}

func (c *Client) goalWorkers(ctx context.Context, g protocol.Goal, cp protocol.GoalCheckpoint, session string) (string, error) {
	batches, _, err := c.goalBatches(ctx, cp)
	if err != nil || len(batches) == 0 {
		return "", err
	}
	latest, order := map[string]goalBatchTask{}, []string{}
	parents := map[string]string{}
	for _, batch := range batches {
		for _, task := range batch.Tasks {
			if task.RunID == "" || strings.TrimSpace(task.Role) == "" {
				continue
			}
			key := task.Mode + "\x00" + task.Role
			if _, seen := latest[key]; !seen {
				order = append(order, key)
			}
			latest[key] = task
			parents[key] = batch.Lead
		}
	}
	lines := make([]string, 0, len(order))
	sessions := map[string]string{}
	for _, key := range order {
		task := latest[key]
		parent := parents[key]
		if _, ok := sessions[parent]; !ok && session != "" {
			id, err := c.leadSession(ctx, parent, g)
			if err != nil {
				return "", err
			}
			sessions[parent] = id
		}
		size, err := c.goalConversation(ctx, task.RunID)
		if err != nil {
			return "", err
		}
		advice := "go on with it"
		switch {
		case session == "" || sessions[parent] != session:
			advice = "start fresh: this TASK belongs to a different lead session"
		case slices.Contains(goalFreshSlots, task.ModelSlot):
			advice = "start fresh: a review or a check looks again"
		case size > goalWorkerBudget:
			advice = fmt.Sprintf("start fresh: its conversation passed %d tokens", goalWorkerBudget)
		}
		lines = append(lines, fmt.Sprintf("- %s · %s · model_slot %s · batch %d · run %s · %s · conversation about %d tokens · %s",
			strings.Join(strings.Fields(task.Role), " "), task.Mode, task.ModelSlot, task.batch, task.RunID, task.State, size, advice))
	}
	if len(lines) == 0 {
		return "", nil
	}
	return "\n" + protocol.RelayWorkersHeader + strings.Join(lines, "\n"), nil
}

func (c *Client) leadSession(ctx context.Context, id string, g protocol.Goal) (string, error) {
	run, err := c.Snapshot(ctx, id)
	if err != nil {
		return "", err
	}
	var header struct {
		Session string           `json:"session_id"`
		Parent  string           `json:"parent_run_id"`
		Request protocol.Request `json:"request"`
	}
	if json.Unmarshal(goalRaw(run), &header) != nil || header.Parent != "" || header.Request.Intent == nil ||
		*header.Request.Intent != g.Intent.Reference() || header.Request.Goal == nil || header.Request.Goal.ID != g.ID ||
		header.Request.Workspace != g.Spec.Template.Workspace || protocol.ValidateID(header.Session) != nil {
		return "", fmt.Errorf("unbound lead session")
	}
	return header.Session, nil
}

func (c *Client) goalConversation(ctx context.Context, runID string) (int64, error) {
	var size int64
	_, err := c.Events(ctx, runID, 0, func(event protocol.Event) error {
		if event.Kind != "usage" {
			return nil
		}
		var body struct {
			Usage struct {
				Normalized struct {
					Total int64 `json:"total_input_tokens"`
				} `json:"normalized"`
			} `json:"usage"`
		}
		if json.Unmarshal(goalRaw(event), &body) == nil && body.Usage.Normalized.Total > 0 {
			size = body.Usage.Normalized.Total
		}
		return nil
	})
	return size, err
}

func (c *Client) goalWithWorkers(ctx context.Context, g protocol.Goal, cp protocol.GoalCheckpoint, decision protocol.GoalDecision) protocol.GoalDecision {
	var request protocol.Request
	if json.Unmarshal(decision.Payload, &request) != nil || request.SourceRunID != "" {
		return decision
	}
	if len(cp.LeadRuns) > 0 && request.SessionID != "" {
		session, err := c.leadSession(ctx, cp.LeadRuns[len(cp.LeadRuns)-1], g)
		if err != nil {
			session = ""
		}
		request.SessionID = session
	}
	list, err := c.goalWorkers(ctx, g, cp, request.SessionID)
	switch {
	case err != nil:
		request.Prompt += "\n" + protocol.RelayWorkersHeader + "(not readable this turn; go by the TASK reports you have)"
	default:
		request.Prompt += list
	}
	decision.Payload = goalRaw(request)
	return decision
}
