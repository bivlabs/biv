package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/bivlabs/biv/core/internal/intents"
)

type GoalRunReference struct {
	ID          RunID                 `json:"id"`
	SessionID   SessionID             `json:"session_id"`
	Sequence    uint64                `json:"sequence"`
	State       State                 `json:"state"`
	ParentRunID RunID                 `json:"parent_run_id,omitempty"`
	OperationID string                `json:"operation_id"`
	Mode        string                `json:"mode"`
	Intent      *intents.Reference    `json:"intent,omitempty"`
	FinalReply  *GoalReceiptReference `json:"final_reply,omitempty"`
}

type GoalPendingDecision struct {
	Kind         string               `json:"kind"`
	ID           string               `json:"id"`
	ActionSHA256 string               `json:"action_sha256"`
	Source       GoalReceiptReference `json:"source"`
}

type GoalActivity struct {
	Goal             Goal                  `json:"goal"`
	Runs             []GoalRunReference    `json:"runs"`
	PendingDecisions []GoalPendingDecision `json:"pending_decisions"`
}

func (e *Engine) GoalActivity(ctx context.Context, id string) (GoalActivity, error) {
	if err := ctx.Err(); err != nil {
		return GoalActivity{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return GoalActivity{}, ErrClosed
	}
	j := e.goals[id]
	if j == nil {
		return GoalActivity{}, ErrGoalNotFound
	}
	if j.problem != "" {
		return GoalActivity{}, fmt.Errorf("goal journal unavailable: %s", j.problem)
	}
	if err := e.checkWorkspaceAvailableLocked(j.goal.Spec.Template.Workspace); err != nil {
		return GoalActivity{}, err
	}
	goal, err := j.snapshot()
	if err != nil {
		return GoalActivity{}, err
	}
	result := GoalActivity{Goal: goal, Runs: []GoalRunReference{}, PendingDecisions: []GoalPendingDecision{}}
	for _, active := range e.runs {
		journal := active.journal
		journal.mu.Lock()
		run := journal.run
		if run.Request.Goal == nil || run.Request.Goal.ID != id {
			journal.mu.Unlock()
			continue
		}
		item := GoalRunReference{ID: run.ID, SessionID: run.SessionID, Sequence: run.Sequence, State: run.State,
			ParentRunID: run.ParentRunID, OperationID: run.Request.Goal.OperationID, Mode: run.Request.Mode, Intent: run.Request.Intent}
		if item.Intent != nil {
			copy := *item.Intent
			item.Intent = &copy
		}
		err := func() error {
			if sequence := journal.index.activityFinal; sequence != 0 {
				event, err := journal.eventLocked(sequence)
				if err != nil {
					return err
				}
				data, err := goalEventReceipt(event)
				if err != nil {
					return err
				}
				var ref GoalReceiptReference
				if err := json.Unmarshal(data, &ref); err != nil {
					return err
				}
				item.FinalReply = &ref
			}
			if run.State == Running {
				for _, sequence := range journal.index.activityPending {
					event, err := journal.eventLocked(sequence)
					if err != nil {
						return err
					}
					kind, identity, digest := "question", "", ""
					if event.Kind == "approval_requested" && event.Approval != nil {
						kind, identity, digest = "approval", event.Approval.ID, event.Approval.SHA256
					} else {
						identity, digest = event.Question.ID, event.Question.SHA256
					}
					data, err := goalEventReceipt(event)
					if err != nil {
						return err
					}
					var ref GoalReceiptReference
					if err := json.Unmarshal(data, &ref); err != nil {
						return err
					}
					result.PendingDecisions = append(result.PendingDecisions, GoalPendingDecision{Kind: kind, ID: identity, ActionSHA256: digest, Source: ref})
				}
			}
			return nil
		}()
		journal.mu.Unlock()
		if err != nil {
			return GoalActivity{}, err
		}
		result.Runs = append(result.Runs, item)
	}
	sort.Slice(result.Runs, func(i, j int) bool { return result.Runs[i].ID < result.Runs[j].ID })
	sort.Slice(result.PendingDecisions, func(i, j int) bool {
		a, b := result.PendingDecisions[i].Source, result.PendingDecisions[j].Source
		if a.RunID != b.RunID {
			return a.RunID < b.RunID
		}
		return a.Sequence < b.Sequence
	})
	return result, nil
}
