package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func goalLead(g protocol.Goal, cp *protocol.GoalCheckpoint, extra string, repair bool) (protocol.GoalDecision, error) {
	if cp.Plan == nil || len(cp.Checks) == 0 {
		return protocol.GoalDecision{}, fmt.Errorf("a lead needs recorded plan agreement and required checks")
	}
	if scope := g.Spec.Template.Evidence; scope != nil && scope.GraphPlan != nil {
		extra += "\nUse the pinned verification scope. Include newly observed check dependencies in task_graph evidence_inputs before work starts. " +
			"Declare each writer's complete write_scope. The engine adds all writers to the shared baseline; scheduling dependencies alone do not declare source inputs. " +
			"Do not hide source or a write target as an artifact. If preflight refuses the plan, use the recorded cause and retry condition to correct it within the granted scope before trying again."
	}
	opening := "Lead the agreed work to its end."
	if cp.Lead {
		opening = "Go on leading the agreed work to its end."
	}
	request, err := goalRequest(g, "plan", protocol.ApplicationInstructions("plan")+protocol.LeadInstructions(g.Spec.ModelSlots),
		opening+"\nIntent:\n"+string(g.Intent.Change.Document)+"\nPinned required checks:\n"+string(goalRaw(cp.Checks))+extra)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	switch {
	case repair:
		goalMemoryGate(g, &request, protocol.GateScopeCheck)
	case cp.DetourReturn:
		goalMemoryGate(g, &request, protocol.GateDetourReturn)
	case cp.Stage == "agreed" && !cp.Lead && g.Spec.Template.MemoryGate != nil &&
		g.Spec.Template.MemoryGate.Point == protocol.GatePlanAgreement && request.MemoryScope != "":
		request.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	}
	cp.DetourReturn = false
	cp.Lead, cp.EngineChecks = true, true
	cp.Review, cp.ReviewReceipt, cp.SelectedChecks, cp.Comparison, cp.CheckRun = nil, nil, nil, "", nil
	return goalPropose(g, cp, "leading", "submit", request, repair), nil
}

func (c *Client) goalDetour(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, receipt json.RawMessage) error {
	var run struct {
		RunID    string `json:"run_id"`
		Sequence uint64 `json:"sequence"`
	}
	if g.Spec.Template.MemoryGate == nil || !cp.Lead || g.Spec.Template.MemoryScope == "" ||
		json.Unmarshal(receipt, &run) != nil || run.RunID == "" {
		return nil
	}
	graphs, err := c.Graphs(ctx, run.RunID)
	if err != nil {
		return err
	}
	var ended []string
	for _, graph := range graphs {
		switch graph.State {
		case "interrupted", "completed", "failed", "cancelled":
		default:
			continue
		}
		ended = append(ended, graph.ID)
	}
	if len(ended) > 0 {
		events, err := c.intentSubjectPrefix(ctx, protocol.IntentEvidenceRef{RunID: run.RunID, Sequence: run.Sequence})
		if err != nil {
			return err
		}
		for _, event := range events {
			if restated, err := protocol.DecodeMemoryGateGraph(event); err == nil {
				ended = slices.DeleteFunc(ended, func(id string) bool { return id == restated.GraphID })
			}
		}
	}
	if len(ended) > 0 {
		cp.DetourReturn = true
	}
	return nil
}

func goalLeadNotes(g protocol.Goal, cp *protocol.GoalCheckpoint) string {
	notes := goalNewNotes(g, *cp)
	if len(notes) == 0 {
		return ""
	}
	words := make([]string, 0, len(notes))
	for _, note := range notes {
		words = append(words, note.Text)
	}
	cp.NotesSeen = notes[len(notes)-1].ControlRevision
	return "\n" + protocol.RelayNotesHeader + goalExcerpt(strings.Join(words, protocol.RelayNotesSeparator))
}

func goalLeadResult(g protocol.Goal, cp *protocol.GoalCheckpoint, result protocol.GoalOperationResult, events []protocol.Event, text string) (protocol.GoalDecision, error) {
	if pending := cp.PendingRepair; pending != nil {
		cp.PendingRepair = nil
		decision, err := goalLead(g, cp, goalLeadRepair+pending.Reason+goalLeadNotes(g, cp), true)
		decision.FailedChecks, decision.AdviceRuns = pending.Failed, goalAdviceRuns(events)
		return decision, err
	}
	if cp.Build == nil {
		cp.Build = goalLeadBuild(events)
	}
	if notes := goalLeadNotes(g, cp); notes != "" {
		return goalLead(g, cp, notes, false)
	}
	lead, err := protocol.ParseLeadBlock(text)
	switch {
	case err != nil:
		return goalLead(g, cp, "\nYour last turn did not end with one valid "+protocol.RelayLeadFence+" block ("+err.Error()+"); end this turn with one.", false)
	case lead.Status == "ask":
		saved := result
		cp.SavedResult = &saved
		return goalHold(g, *cp, "Plan asks the user: "+lead.Question, false), nil
	case lead.Status == "continue":
		return goalLead(g, cp, "", false)
	case cp.Build == nil:
		return goalLead(g, cp, "\nNo Work child has finished yet; hand the work to Work children before you end with "+lead.Status+".", false)
	case lead.Status == "check":
		batch := goalStepChecks(cp.Checks, lead.Step)
		if len(batch) == 0 {
			return goalLead(g, cp, "\nThe plan pins no checks for step "+lead.Step+"; name one of its verification steps.", false)
		}
		cp.BatchStep = lead.Step
		return goalPropose(g, cp, "batch-checking", "check", protocol.GoalCheckOperation{
			RunID: cp.Build.RunID, Checks: goalCheckCommands(batch)}, false), nil
	}
	return goalPropose(g, cp, "checking", "check", protocol.GoalCheckOperation{
		RunID: cp.Build.RunID, Checks: goalCheckCommands(cp.Checks)}, false), nil
}

func goalStepChecks(checks []protocol.GoalRequiredCheck, step string) []protocol.GoalRequiredCheck {
	var batch []protocol.GoalRequiredCheck
	for _, check := range checks {
		if check.StepID == step {
			batch = append(batch, check)
		}
	}
	return batch
}

func (c *Client) goalBatchChecked(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result protocol.GoalOperationResult) (protocol.GoalDecision, error) {
	ref, ok := goalReceiptRun(result)
	if !ok {
		return protocol.GoalDecision{}, fmt.Errorf("the engine's batch check did not complete")
	}
	batch := *cp
	batch.Checks = goalStepChecks(cp.Checks, cp.BatchStep)
	events, err := c.goalCheckRun(ctx, g, batch, ref, result.OperationID)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	report := "\nBiv Core ran the pinned checks of step " + cp.BatchStep + " and all passed."
	if _, err := selectGoalChecks(events, batch.Checks); err != nil {
		report = "\n" + goalCheckFailures(events, batch.Checks)
	}
	cp.BatchChecks = append(cp.BatchChecks, ref)
	cp.BatchStep = ""
	return goalLead(g, cp, report+goalLeadNotes(g, cp), false)
}

func goalAdviceRuns(events []protocol.Event) []string {
	var advice []string
	for _, event := range events {
		if event.Kind != "task_result" {
			continue
		}
		var body struct {
			TaskResult *struct {
				Run struct {
					ID      string         `json:"id"`
					State   protocol.State `json:"state"`
					Request struct {
						Mode       string `json:"mode"`
						ModelSlot  string `json:"model_slot"`
						AllowWrite bool   `json:"allow_write"`
						AllowExec  bool   `json:"allow_exec"`
					} `json:"request"`
				} `json:"run"`
			} `json:"task_result"`
		}
		if json.Unmarshal(goalRaw(event), &body) != nil || body.TaskResult == nil {
			continue
		}
		run := body.TaskResult.Run
		r := run.Request
		if run.State == protocol.Completed && r.Mode == "plan" && !r.AllowWrite && !r.AllowExec &&
			(r.ModelSlot == "consult" || r.ModelSlot == "review") && !slices.Contains(advice, run.ID) {
			advice = append(advice, run.ID)
		}
	}
	return advice
}

func goalLeadBuild(events []protocol.Event) *protocol.IntentEvidenceRef {
	var first *protocol.IntentEvidenceRef
	var started time.Time
	for _, event := range events {
		if event.Kind != "task_result" {
			continue
		}
		var body struct {
			TaskResult *struct {
				Run struct {
					ID        string         `json:"id"`
					Sequence  uint64         `json:"sequence"`
					State     protocol.State `json:"state"`
					CreatedAt time.Time      `json:"created_at"`
					Request   struct {
						Mode string `json:"mode"`
					} `json:"request"`
				} `json:"run"`
			} `json:"task_result"`
		}
		if json.Unmarshal(goalRaw(event), &body) != nil || body.TaskResult == nil {
			continue
		}
		run := body.TaskResult.Run
		if run.State == protocol.Completed && run.Request.Mode == "work" && (first == nil || run.CreatedAt.Before(started)) {
			first, started = &protocol.IntentEvidenceRef{RunID: run.ID, Sequence: run.Sequence}, run.CreatedAt
		}
	}
	return first
}
