package client

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func goalNewNotes(g protocol.Goal, cp protocol.GoalCheckpoint) []protocol.GoalNote {
	var notes []protocol.GoalNote
	for _, note := range g.Notes {
		if note.ControlRevision > cp.NotesSeen {
			notes = append(notes, note)
		}
	}
	return notes
}

func goalConsultable(stage string) bool {
	switch stage {
	case "intake", "planning", "building", "checking", "repairing", "reviewing", "comparing":
		return true
	}
	return false
}

func goalReceiptRun(result protocol.GoalOperationResult) (protocol.IntentEvidenceRef, bool) {
	var receipt struct {
		RunID    string         `json:"run_id"`
		Sequence uint64         `json:"sequence"`
		State    protocol.State `json:"state"`
	}
	if json.Unmarshal(result.Receipt, &receipt) != nil || receipt.RunID == "" || receipt.State != protocol.Completed {
		return protocol.IntentEvidenceRef{}, false
	}
	return protocol.IntentEvidenceRef{RunID: receipt.RunID, Sequence: receipt.Sequence}, true
}

func goalConsult(g protocol.Goal, cp *protocol.GoalCheckpoint, result *protocol.GoalOperationResult, notes []protocol.GoalNote) (protocol.GoalDecision, error) {
	words := make([]string, 0, len(notes))
	for _, note := range notes {
		words = append(words, note.Text)
	}
	request, err := goalRequest(g, "plan", protocol.ApplicationInstructions("plan")+protocol.RelayConsultInstructions(),
		"Original intent:\n"+string(g.Intent.Change.Document)+
			"\nThe relay is at stage "+cp.Stage+"; its last operation ("+result.Kind+") has just ended.\n"+
			protocol.RelayNotesHeader+goalExcerpt(strings.Join(words, protocol.RelayNotesSeparator)))
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	source := cp.Build
	if ref, ok := goalReceiptRun(*result); ok && cp.Stage == "building" {
		source = &ref
	}
	if source != nil {
		request.SourceRunID, request.SourceSequence = source.RunID, source.Sequence
	}
	saved := *result
	cp.Consult = &protocol.GoalConsult{Stage: cp.Stage, Expected: cp.ExpectedKind, Result: &saved, Notes: notes[len(notes)-1].ControlRevision}
	cp.Version, cp.Stage, cp.ExpectedKind, cp.IssuedAt = 1, "consulting", "submit", g.Sequence
	cp.SavedResult, cp.SavedDefinition = nil, nil
	return protocol.GoalDecision{Sequence: g.Sequence, PolicySHA: g.Policy.SHA256, Checkpoint: goalRaw(cp),
		Kind: "submit", Payload: goalRaw(request)}, nil
}

func (c *Client) goalConsulted(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result protocol.GoalOperationResult) (protocol.GoalDecision, error) {
	consult := cp.Consult
	if consult == nil || consult.Result == nil {
		return protocol.GoalDecision{}, fmt.Errorf("the checkpoint lost the result Plan's reading interrupted")
	}
	cp.Stage, cp.ExpectedKind, cp.SavedResult, cp.Consult = consult.Stage, consult.Expected, consult.Result, nil
	decision, err := c.goalRelayDecision(ctx, g, result)
	if err != nil {
		return goalHold(g, *cp, "Plan's answer to the user's note could not be used ("+err.Error()+"). Resuming asks Plan again.", false), nil
	}
	cp.NotesSeen = consult.Notes
	switch decision.Action {
	case "continue":
		return c.goalAdvance(ctx, g, cp, consult.Result)
	case "repair":
		cp.RepairReason = goalExcerpt(strings.TrimSpace(cp.RepairReason + "\nThe user asked for a correction during the relay. Plan: " + decision.Reason))
		if consult.Stage == "intake" || consult.Stage == "planning" || consult.Stage == "repairing" {
			return c.goalAdvance(ctx, g, cp, consult.Result)
		}
		if cp.Lead {
			return goalLead(g, cp, "\nThe user asked for a correction (data):\n"+cp.RepairReason, false)
		}
		return c.goalBuild(ctx, g, cp)
	}
	return goalHold(g, *cp, "Plan on the user's note: "+decision.Reason+" Resuming continues the agreed work; stopping ends it.", false), nil
}

func (c *Client) goalRelayDecision(ctx context.Context, g protocol.Goal, result protocol.GoalOperationResult) (protocol.RelayDecision, error) {
	var decision protocol.RelayDecision
	ref, ok := goalReceiptRun(result)
	if !ok || result.Outcome != "succeeded" || result.Error != "" {
		return decision, fmt.Errorf("Plan's reading did not complete")
	}
	events, err := c.goalRun(ctx, g, ref, result.OperationID, "plan")
	if err != nil {
		return decision, err
	}
	_, text, err := goalFinalReply(events)
	if err != nil {
		return decision, err
	}
	if err := protocol.ParseGoalBlock(text, protocol.RelayFence, &decision); err != nil {
		return decision, err
	}
	if decision.Version != 1 || decision.Action != "continue" && decision.Action != "repair" && decision.Action != "hold" ||
		decision.Action != "continue" && strings.TrimSpace(decision.Reason) == "" {
		return decision, fmt.Errorf("the relay block needs version 1 and continue, or repair or hold with a reason")
	}
	return decision, nil
}
