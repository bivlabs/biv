package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) GoalStep(ctx context.Context, g protocol.Goal) (protocol.GoalDecision, error) {
	if protocol.ValidateID(g.ID) != nil || g.Sequence == 0 || !protocol.GoalDigest(g.Policy.SHA256) ||
		g.Intent.Reference().Validate() != nil || g.Spec.Template.Workspace != g.Intent.Change.Workspace {
		return protocol.GoalDecision{}, fmt.Errorf("%w: invalid goal policy input", protocol.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	httpClient := *c.http
	base := httpClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	httpClient.Transport = &goalReadTransport{base: base, bytes: goalPolicyReadBytes}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	reader := &Client{http: &httpClient, capability: c.capability, prefixes: make(map[string][]protocol.Event)}
	cp := protocol.GoalCheckpoint{Version: 1, Stage: "start", Intent: g.Intent.Reference()}
	if len(g.Checkpoint) != 0 {
		if len(g.Checkpoint) > 64<<10 {
			return protocol.GoalDecision{}, fmt.Errorf("goal checkpoint exceeds 64 KiB")
		}
		if err := protocol.DecodeGoalJSON(g.Checkpoint, &cp); err != nil {
			return goalHold(g, cp, "invalid application checkpoint: "+err.Error(), false), nil
		}
	}
	if result := g.LastResult; result != nil && result.Kind != "hold" &&
		result.Kind == cp.ExpectedKind && result.OperationID != cp.PreviousOperation {
		copy := *result
		if copy.Kind == "define" {
			cp.SavedDefinition = nil
			var record protocol.IntentRecord
			if json.Unmarshal(copy.Receipt, &record) == nil {
				ref := record.Reference()
				cp.SavedDefinition = &ref
			}
			copy.Receipt = nil
		}
		cp.SavedResult = &copy
	}
	decision, err := reader.goalStep(ctx, g, &cp)
	if err != nil && (cp.Stage == "reflecting" || cp.Stage == "remembering") &&
		g.State == "active" && g.Operation == nil && g.Completion != nil && cp.Intent == g.Intent.Reference() {
		decision, err = goalMemoryFinish(g, &cp, "skipped", err.Error())
	}
	if err != nil {
		decision = goalHold(g, cp, err.Error(), false)
		decision.Payload = goalRaw(protocol.GoalHoldOperation{Reason: err.Error(), Code: protocol.GoalStopPolicyError})
	}
	if err == nil && decision.Kind == "submit" {
		var next protocol.GoalCheckpoint
		if json.Unmarshal(decision.Checkpoint, &next) == nil && next.Stage == "leading" {
			decision = reader.goalWithWorkers(ctx, g, next, decision)
		}
	}
	if len(goalRaw(decision)) > protocol.GoalPolicyMaxBytes || len(decision.Checkpoint) > 64<<10 {
		return protocol.GoalDecision{}, fmt.Errorf("proposed policy output or checkpoint exceeds its byte limit")
	}
	return decision, nil
}

func goalHold(g protocol.Goal, cp protocol.GoalCheckpoint, reason string, incomplete bool) protocol.GoalDecision {
	if len(reason) > 4096 {
		reason = strings.ToValidUTF8(reason[:4096], "")
	}
	return protocol.GoalDecision{Sequence: g.Sequence, PolicySHA: g.Policy.SHA256, Checkpoint: goalRaw(cp),
		Kind: "hold", Payload: goalRaw(protocol.GoalHoldOperation{Reason: reason, Incomplete: incomplete})}
}

func goalPropose(g protocol.Goal, cp *protocol.GoalCheckpoint, stage, kind string, payload any, repair bool) protocol.GoalDecision {
	if cp.SavedResult != nil {
		cp.PreviousOperation = cp.SavedResult.OperationID
	}
	cp.Version, cp.Stage, cp.IssuedAt, cp.ExpectedKind = 1, stage, g.Sequence, kind
	cp.SavedResult, cp.SavedDefinition = nil, nil
	return protocol.GoalDecision{Sequence: g.Sequence, PolicySHA: g.Policy.SHA256,
		Checkpoint: goalRaw(cp), Kind: kind, Payload: goalRaw(payload), Repair: repair}
}

func (c *Client) goalStep(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalDecision, error) {
	if g.State != "active" || g.Operation != nil {
		return goalHold(g, *cp, "goal is not active or an operation is still pending", false), nil
	}
	if g.UncertainRun != "" && g.ReconciledRun != g.UncertainRun {
		return goalHold(g, *cp, "uncertain execution requires operator reconciliation", false), nil
	}
	if g.Spec.Template.Auth != "oauth" && !g.AssignedAPI {
		return goalHold(g, *cp, "API-key goal requires a recorded operator assignment", false), nil
	}
	if g.Usage.Runs < 0 || g.Usage.Repairs < 0 || g.Limits.Repairs < 0 {
		return protocol.GoalDecision{}, fmt.Errorf("invalid goal resource counters")
	}
	latest, err := c.Intent(ctx, g.Intent.Change.Workspace, g.Intent.Change.ID, 0)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	if latest.Reference() != g.Intent.Reference() {
		return goalHold(g, *cp, "latest intent differs from the goal pin; explicit re-pin required", false), nil
	}
	doc, err := protocol.ParseIntentDocument(g.Intent.Change.Document)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	if cp.Version == 1 && cp.Stage == "agreed" {
		return c.goalAgreed(ctx, g, cp)
	}
	if cp.Version == 1 && cp.Stage == "start" {
		if g.LastResult != nil && g.LastResult.Kind != "hold" || cp.Intent != g.Intent.Reference() {
			return protocol.GoalDecision{}, fmt.Errorf("unconsumed operation or changed intent at policy start")
		}
		cp.Intent = g.Intent.Reference()
		stage, instructions := "planning", protocol.GoalPlanningInstructions()
		if doc.Definition == nil {
			stage, instructions = "intake", protocol.GoalIntakeInstructions()
		}
		request, err := goalRequest(g, "plan", instructions, "Original admitted intent:\n"+string(g.Intent.Change.Document))
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		request.ObserveWorkspace = true
		return goalPropose(g, cp, stage, "submit", request, false), nil
	}
	if cp.Version != 1 || cp.Intent.Validate() != nil || cp.IssuedAt == 0 || cp.IssuedAt >= g.Sequence {
		return protocol.GoalDecision{}, fmt.Errorf("unsupported or unadvanced goal checkpoint")
	}
	expected := map[string]string{"intake": "submit", "defining": "define", "planning": "submit",
		"building": "submit", "leading": "submit", "batch-checking": "check", "checking": "check", "consulting": "submit", "repairing": "submit", "reviewing": "review", "comparing": "submit", "accepting": "accept",
		"reflecting": "reflect", "remembering": "remember", "finished": "finish"}
	if expected[cp.Stage] == "" || cp.ExpectedKind != expected[cp.Stage] {
		return protocol.GoalDecision{}, fmt.Errorf("checkpoint stage and expected operation disagree")
	}
	defining := cp.Stage == "defining" && cp.Intent.ID == g.Intent.Change.ID &&
		cp.Intent.Revision+1 == g.Intent.Revision && cp.DefinitionSHA256 == g.Intent.SHA256
	if cp.Intent != g.Intent.Reference() && !defining {
		return protocol.GoalDecision{}, fmt.Errorf("checkpoint intent differs; explicit re-pin must reset application progress")
	}
	result := g.LastResult
	resumed := result != nil && result.Kind == "hold"
	if resumed {
		result = cp.SavedResult
	}
	if cp.Stage == "reflecting" || cp.Stage == "remembering" {
		return c.goalMemoryResult(ctx, g, cp, result)
	}
	if result == nil || result.Kind != cp.ExpectedKind || result.OperationID == "" ||
		result.OperationID == cp.PreviousOperation {
		return protocol.GoalDecision{}, fmt.Errorf("missing or replayed result for the pending policy operation")
	}
	if cp.Stage == "consulting" {
		return c.goalConsulted(ctx, g, cp, *result)
	}
	if cut := goalLeadCut(result.Outcome, resumed); cp.Stage == "leading" && cut != "" {
		goalLeadRan(cp, result.Receipt)
		if err := c.goalDetour(ctx, g, cp, result.Receipt); err != nil {
			return protocol.GoalDecision{}, err
		}
		return goalLead(g, cp, "\nYour last turn "+cut+" before it ended; check what it and its children left, then go on."+
			goalLeadNotes(g, cp), false)
	}
	if cp.Lead && (cp.Stage == "checking" || cp.Stage == "batch-checking") {
		if result.Outcome == protocol.GoalOutcomeUndecidable {
			return goalUndecidable(g, cp)
		}
		cp.CheckReruns, cp.CheckNote = 0, ""
	}
	if (cp.Stage == "accepting" || cp.Stage == "finished") && len(result.Audit) > 0 {
		return c.goalRepair(ctx, g, cp, protocol.AuditRefusal(result.Audit), nil, nil)
	}
	if result.Outcome != "succeeded" || result.Error != "" {
		if decision, handled, err := c.recoverGoalLead(ctx, g, cp, *result); handled {
			return decision, err
		}
		return protocol.GoalDecision{}, fmt.Errorf("operation %s ended %s: %s; operator direction required",
			result.Kind, result.Outcome, result.Error)
	}
	if notes := goalNewNotes(g, *cp); len(notes) > 0 && goalConsultable(cp.Stage) {
		return goalConsult(g, cp, result, notes)
	}
	return c.goalAdvance(ctx, g, cp, result)
}

func (c *Client) goalAdvance(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result *protocol.GoalOperationResult) (protocol.GoalDecision, error) {
	defining := cp.Stage == "defining" && cp.Intent.ID == g.Intent.Change.ID &&
		cp.Intent.Revision+1 == g.Intent.Revision && cp.DefinitionSHA256 == g.Intent.SHA256
	switch cp.Stage {
	case "defining":
		var recorded protocol.IntentRecord
		if g.LastResult.Kind == "hold" && cp.SavedDefinition != nil && *cp.SavedDefinition == g.Intent.Reference() {
			recorded = g.Intent
		} else if err := json.Unmarshal(result.Receipt, &recorded); err != nil {
			return protocol.GoalDecision{}, fmt.Errorf("missing original definition result")
		}
		if !defining || recorded.Reference() != g.Intent.Reference() {
			return protocol.GoalDecision{}, fmt.Errorf("definition result differs from the proposed original-preserving document")
		}
		request, err := goalRequest(g, "plan", protocol.GoalPlanningInstructions(),
			"Plan the exact newly defined intent:\n"+string(recorded.Change.Document))
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		if cp.Intake != nil {
			request.SourceRunID, request.SourceSequence, request.ReuseReads = cp.Intake.RunID, cp.Intake.Sequence, true
			recall, err := c.goalRecallContext(ctx, *cp.Intake)
			if err != nil {
				return protocol.GoalDecision{}, err
			}
			request.Prompt += recall
		}
		cp.Intent = recorded.Reference()
		return goalPropose(g, cp, "planning", "submit", request, false), nil
	case "reviewing":
		var ref protocol.GoalReceiptReference
		if err := json.Unmarshal(result.Receipt, &ref); err != nil {
			return protocol.GoalDecision{}, err
		}
		review, err := c.goalReview(ctx, g, *cp, ref)
		if err != nil {
			if errors.Is(err, errGoalChecks) {
				return c.goalRepair(ctx, g, cp, err.Error(), nil, nil)
			}
			return protocol.GoalDecision{}, err
		}
		cp.Review, cp.ReviewReceipt = &review, &ref
		request, err := goalRequest(g, "plan", protocol.IntentComparisonInstructions(), "Compare the original task")
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		goalUseSlot(g, &request, "review")
		request.ReviewReference = &review
		request, err = c.PrepareIntentComparison(ctx, request, protocol.IntentEvidenceRef{RunID: review.RunID, Sequence: review.Sequence})
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		batches, short, err := c.goalBatches(ctx, *cp)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		checks, err := c.goalEngineChecks(ctx, *cp)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		if len(checks) > 0 {
			request.Instructions += goalEngineChecksInstruction
		}
		tasks, err := c.goalTaskEvidence(ctx, *cp, batches)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		if len(tasks) > 0 {
			request.Instructions += goalTaskEvidenceInstruction
		}
		if len(batches) > 0 {
			request.Instructions += goalBatchesInstruction
		}
		request.Instructions += goalBudgetInstructions(g)
		goalMemoryGate(g, &request, protocol.GateIntentComparison)
		var refs []protocol.IntentEvidenceRef
		if cp.Plan != nil {
			refs = append(refs, protocol.IntentEvidenceRef{RunID: cp.Plan.RunID, Sequence: cp.Plan.Sequence})
		}
		if cp.Intake != nil {
			refs = append(refs, *cp.Intake)
		}
		recall, err := c.goalRecallContext(ctx, refs...)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		if recall != "" || len(batches) > 0 || len(checks) > 0 || len(tasks) > 0 {
			head, data, _ := strings.Cut(request.Prompt, "\n")
			var bundle map[string]json.RawMessage
			if err := json.Unmarshal([]byte(data), &bundle); err != nil {
				return protocol.GoalDecision{}, err
			}
			if recall != "" {
				bundle["prior_sources"] = json.RawMessage(strings.TrimPrefix(recall, goalRecallHeader))
			}
			if len(batches) > 0 {
				bundle[goalBatchesField] = goalBatchesBlock(batches, short, goalBatchBudget)
			}
			if len(checks) > 0 {
				bundle[goalEngineChecksField] = goalRaw(checks)
			}
			if len(tasks) > 0 {
				bundle[goalTaskEvidenceField] = goalRaw(tasks)
			}
			request.Prompt = head + "\n" + string(goalRaw(bundle))
		}
		return goalPropose(g, cp, "comparing", "submit", request, false), nil
	case "accepting":
		var ref protocol.GoalReceiptReference
		if err := json.Unmarshal(result.Receipt, &ref); err != nil {
			return protocol.GoalDecision{}, err
		}
		if err := c.goalAcceptance(ctx, g, *cp, ref); err != nil {
			return protocol.GoalDecision{}, err
		}
		cp.Acceptance, cp.RepairReason = &ref, ""
		return c.goalMemoryStart(ctx, g, cp)
	case "checking":
		return c.goalChecked(ctx, g, cp, *result)
	case "batch-checking":
		return c.goalBatchChecked(ctx, g, cp, *result)
	case "intake", "planning", "building", "repairing", "comparing", "leading":
		return c.goalSubmitted(ctx, g, cp, *result)
	default:
		return protocol.GoalDecision{}, fmt.Errorf("unsupported pending application stage %q", cp.Stage)
	}
}

func (c *Client) goalSubmitted(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result protocol.GoalOperationResult) (protocol.GoalDecision, error) {
	var receipt struct {
		RunID    string         `json:"run_id"`
		Sequence uint64         `json:"sequence"`
		State    protocol.State `json:"state"`
	}
	if json.Unmarshal(result.Receipt, &receipt) != nil || receipt.State != protocol.Completed {
		return protocol.GoalDecision{}, fmt.Errorf("submitted run did not complete successfully")
	}
	ref := protocol.IntentEvidenceRef{RunID: receipt.RunID, Sequence: receipt.Sequence}
	mode := "plan"
	if cp.Stage == "building" {
		mode = "work"
	}
	events, err := c.goalRun(ctx, g, ref, result.OperationID, mode)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	source, text, err := goalFinalReply(events)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	switch cp.Stage {
	case "intake":
		document, err := protocol.ParseGoalDefinition(text, g.Intent)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		cp.DefinitionSHA256 = fmt.Sprintf("%x", sha256.Sum256(document))
		cp.Intake = &ref
		return goalPropose(g, cp, "defining", "define", protocol.GoalDefinitionOperation{
			Change: protocol.IntentChange{ID: g.Intent.Change.ID, Workspace: g.Intent.Change.Workspace,
				RequestID: goalRequestID(g), ExpectedRevision: g.Intent.Revision, Document: document},
			Source: goalEventRef(source)}, false), nil
	case "planning":
		plan, err := c.Plan(ctx, receipt.RunID)
		if err != nil || plan.Source.Sequence != source.Sequence {
			return protocol.GoalDecision{}, fmt.Errorf("exact defined-intent plan unavailable: %v", err)
		}
		if plan.Plan.Readiness == nil || !plan.Plan.Readiness.Ready {
			return goalHold(g, *cp, "planning must record readiness and resolve its concrete information gaps before agreement", false), nil
		}
		checks, err := protocol.ParseGoalChecks(text, plan.Plan, g.Spec.Template.Workspace)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		planRef := goalEventRef(plan.Source)
		cp.Plan, cp.Checks, cp.Work = &planRef, checks, plan.Plan.Work
		return c.goalBuild(ctx, g, cp)
	case "repairing":
		next := *cp
		next.RepairReason = goalExcerpt(cp.RepairReason + "\nRead-only repair findings:\n" + text)
		return c.goalBuild(ctx, g, &next)
	case "leading":
		goalLeadRan(cp, result.Receipt)
		if err := c.goalDetour(ctx, g, cp, result.Receipt); err != nil {
			return protocol.GoalDecision{}, err
		}
		return goalLeadResult(g, cp, result, events, text)
	case "building":
		cp.Build = &ref
		if cp.EngineChecks {
			return goalPropose(g, cp, "checking", "check", protocol.GoalCheckOperation{
				RunID: ref.RunID, Checks: goalCheckCommands(cp.Checks)}, false), nil
		}
		checks, err := selectGoalChecks(events, cp.Checks)
		if err != nil {
			return c.goalRepair(ctx, g, cp, err.Error(), failedGoalChecks(events, cp.Checks), failedGoalCommands(events, cp.Checks))
		}
		cp.SelectedChecks = checks
		return goalPropose(g, cp, "reviewing", "review", protocol.GoalReviewOperation{RunID: ref.RunID, Checks: checks}, false), nil
	case "comparing":
		cp.Comparison = receipt.RunID
		comparison, err := c.goalComparison(ctx, g, *cp)
		if err != nil {
			return protocol.GoalDecision{}, err
		}
		accepted := goalAccepted(comparison)
		for _, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) != protocol.RelayFence {
				continue
			}
			var decision protocol.RelayDecision
			if err := protocol.ParseGoalBlock(text, protocol.RelayFence, &decision); err != nil {
				return protocol.GoalDecision{}, err
			}
			if decision.Version != 1 || decision.Action != "hold" || strings.TrimSpace(decision.Reason) == "" || accepted {
				return protocol.GoalDecision{}, fmt.Errorf("a closing hold needs an incomplete comparison and a concrete reason")
			}
			return goalHold(g, *cp, decision.Reason, false), nil
		}
		if !accepted {
			return c.goalRepair(ctx, g, cp, "Closing comparison requires original criteria and independent scope and coverage verdicts "+
				"(the agreed checks' quality goes to the closing report, never to a repair):\n"+string(goalRaw(goalRepairable(comparison.Comparison))), nil, nil)
		}
		return goalPropose(g, cp, "accepting", "accept", protocol.GoalAcceptOperation{
			RunID: cp.Review.RunID, ReviewSequence: cp.Review.Sequence, ComparisonRunID: cp.Comparison,
			ContinueToFinish: true}, false), nil
	}
	return protocol.GoalDecision{}, fmt.Errorf("invalid submitted-run stage")
}

func goalRequestID(g protocol.Goal) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("biv-goal:%s:%d", g.ID, g.Sequence))))
}

func goalRequest(g protocol.Goal, mode, instructions, prompt string) (protocol.Request, error) {
	r := g.Spec.Template
	if mode == "work" {
		instructions += protocol.GoalCommandInstructions()
	}
	instructions += goalBudgetInstructions(g)
	if r.CodeMap {
		instructions += protocol.CodeMapInstructions()
	}
	pin := g.Intent.Reference()
	r.RequestID, r.Mode, r.Instructions, r.Prompt, r.Intent = goalRequestID(g), mode, instructions, prompt, &pin
	r.Goal, r.ReviewReference, r.MemoryGate = nil, nil, nil
	r.SourceRunID, r.SourceSequence, r.ObserveWorkspace = "", 0, true
	r.ReuseReads, r.SourceContext = false, false
	r.AllowWrite, r.AllowExec, r.AllowMemoryWrite = false, false, false
	r.Investigation = false
	if r.MemoryScope != "" && r.MemoryQuery == "" {
		document, err := protocol.ParseIntentDocument(g.Intent.Change.Document)
		if err != nil {
			return r, err
		}
		query := document.Original.Text
		if document.Definition != nil {
			query += "\n" + document.Definition.Objective
		}
		if len(query) > 4096 {
			query = strings.ToValidUTF8(query[:4096], "")
		}
		r.MemoryQuery = strings.TrimSpace(query)
	}
	if mode == "plan" {
		r.Evidence = nil
	}
	if mode == "work" {
		r.AllowWrite, r.AllowExec = g.Grants.Write, g.Grants.Exec
		r.AllowMemoryWrite = g.Grants.MemoryWrite && g.Spec.Template.AllowMemoryWrite
		if r.Evidence == nil || !r.AllowExec {
			return r, fmt.Errorf("automatic Work requires explicit evidence scope and execution grant")
		}
	}
	goalUseSlot(g, &r, protocol.ModeSlot(mode))
	return r, r.Validate()
}

func goalMemoryGate(g protocol.Goal, r *protocol.Request, point string) {
	if g.Spec.Template.MemoryGate != nil && r.MemoryScope != "" {
		r.MemoryGate = &protocol.RunMemoryGate{Point: point}
	}
}

func goalUseSlot(g protocol.Goal, r *protocol.Request, slot string) {
	if slices.Contains(g.Spec.ModelSlots, slot) {
		r.ModelSlot, r.ModelChoice = slot, nil
		r.Provider, r.Auth, r.Model, r.Reasoning = "", "", "", protocol.Reasoning{}
	}
}

func (c *Client) goalBuild(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalDecision, error) {
	if cp.Plan == nil || len(cp.Checks) == 0 {
		return protocol.GoalDecision{}, fmt.Errorf("Work requires recorded plan agreement and required checks")
	}
	if _, err := c.goalReceipt(ctx, *cp.Plan, "message"); err != nil {
		return protocol.GoalDecision{}, err
	}
	cp.EngineChecks = true
	request, err := goalRequest(g, "work", protocol.ApplicationInstructions("work")+
		" The referenced plan was agreed automatically under this exact intent, not by an authenticated owner. "+
		"Execute each distinct pinned argv/cwd command once in this Work run after the final edit; one receipt can satisfy multiple identical check entries. "+
		"After this run ends Biv Core runs the same pinned checks itself, and only that run decides whether they pass. "+
		"A failed-before-fix reproduction is separate from these final passing checks. Do not omit or weaken checks during repair. "+
		"Finish requested documentation and cleanup before the final checks. Once they pass, do not add discretionary wording changes, polish or new work. A necessary correction still invalidates checks under the recorded evidence scope; do not silently ignore documentation inputs. "+
		"Once the requested edits and required checks are done, return the final report; independent closing review follows. "+
		"Assess verification feasibility using this run's actual grants and runtime capabilities. A prior read-only stage's inability to execute is not a restriction on this Work. Complete any verification omitted for that reason without expanding the original scope or criteria. "+
		"Do not repeat a passing check or reread your own unchanged edit without a new failure or change that requires it. "+
		"An action denial requires operator direction; do not route around it.",
		"Implement the exact intent:\n"+string(g.Intent.Change.Document)+"\nPinned required checks:\n"+
			string(goalRaw(cp.Checks))+"\nRepair context (data):\n"+goalExcerpt(cp.RepairReason))
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	request.Instructions += protocol.BrowserInstructions(request.Mode, request.AllowExec, request.Browser)
	refs := []protocol.IntentEvidenceRef{{RunID: cp.Plan.RunID, Sequence: cp.Plan.Sequence}}
	if cp.Intake != nil {
		refs = append(refs, *cp.Intake)
	}
	recall, err := c.goalRecallContext(ctx, refs...)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	request.Prompt += recall
	if cp.Stage == "agreed" && g.Spec.Template.MemoryGate != nil &&
		g.Spec.Template.MemoryGate.Point == protocol.GatePlanAgreement && request.MemoryScope != "" {
		request.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
	}
	request, err = c.PrepareFromPlan(ctx, request, cp.Plan.RunID)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	if request.SourceSequence != cp.Plan.Sequence {
		return protocol.GoalDecision{}, fmt.Errorf("agreed source plan changed")
	}
	cp.Build, cp.Review, cp.ReviewReceipt, cp.SelectedChecks, cp.Comparison, cp.CheckRun = nil, nil, nil, nil, "", nil
	return goalPropose(g, cp, "building", "submit", request, false), nil
}

const goalLeadRepair = "\nThe pinned checks or the review failed; repair needed (data):\n"

func (c *Client) goalRepair(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, reason string, failed []protocol.CheckRef, commands []protocol.GoalCheck) (protocol.GoalDecision, error) {
	if g.Usage.Repairs >= g.Limits.Repairs {
		return c.goalAARBeforeHold(ctx, g, cp, "repair budget exhausted: "+reason)
	}
	cp.RepairReason = goalExcerpt(reason)
	if cp.Lead {
		if slices.Contains(g.Spec.ModelSlots, "consult") && cp.PendingRepair == nil && goalRepeatedUnadvised(g, commands) {
			cp.PendingRepair = &protocol.GoalPendingRepair{Reason: cp.RepairReason, Failed: failed}
			return goalLead(g, cp, "\nThe same pinned check failed again after the last repair (data):\n"+cp.RepairReason+
				"\nBefore the next repair, decide whether to Consult. If you do, wait for its answer and say in one or two"+
				" sentences what it changes; if not, say why. Hand out no fix in this turn, and end it with one "+
				protocol.RelayLeadFence+` block: {"status":"continue"}.`, false)
		}
		decision, err := goalLead(g, cp, goalLeadRepair+cp.RepairReason, true)
		decision.FailedChecks = failed
		return decision, err
	}
	request, err := goalRequest(g, "plan", protocol.ApplicationInstructions("plan")+
		" This is bounded repair research. Keep the original criteria and agreed required checks unchanged. "+
		"Investigate the concrete failure and propose the smallest correction, without a new intake interview or a replacement agreement.",
		"Original intent:\n"+string(g.Intent.Change.Document)+"\nRequired checks:\n"+string(goalRaw(cp.Checks))+
			"\nFailure:\n"+cp.RepairReason)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	if cp.Build != nil {
		request.SourceRunID, request.SourceSequence = cp.Build.RunID, cp.Build.Sequence
	}
	decision := goalPropose(g, cp, "repairing", "submit", request, true)
	decision.FailedChecks = failed
	return decision, nil
}

func goalRepeatedUnadvised(g protocol.Goal, commands []protocol.GoalCheck) bool {
	if g.Progress == nil {
		return false
	}
	same := func(a protocol.GoalCheck) func(protocol.GoalCheck) bool {
		return func(b protocol.GoalCheck) bool { return slices.Equal(a.Argv, b.Argv) && a.CWD == b.CWD }
	}
	return slices.ContainsFunc(commands, func(command protocol.GoalCheck) bool {
		return slices.ContainsFunc(g.Progress.Failed, same(command)) && !slices.ContainsFunc(g.Progress.Advised, same(command))
	})
}

func goalExcerpt(text string) string {
	if len(text) <= 16<<10 {
		return text
	}
	return strings.ToValidUTF8(text[:16<<10], "") + "\n[truncated]"
}

func (c *Client) goalComparison(ctx context.Context, g protocol.Goal, cp protocol.GoalCheckpoint) (protocol.IntentComparisonReceipt, error) {
	if cp.Review == nil || cp.ReviewReceipt == nil || cp.Comparison == "" {
		return protocol.IntentComparisonReceipt{}, fmt.Errorf("comparison requires an exact candidate review")
	}
	review, err := c.goalReview(ctx, g, cp, *cp.ReviewReceipt)
	if err != nil || review != *cp.Review {
		return protocol.IntentComparisonReceipt{}, fmt.Errorf("candidate review proof changed: %v", err)
	}
	comparison, err := c.IntentComparison(ctx, cp.Comparison)
	if err != nil {
		return comparison, err
	}
	ref := comparison.Comparison.ReviewReference
	if ref == nil || *ref != review || comparison.Intent.Reference() != g.Intent.Reference() ||
		comparison.Comparison.Subject != (protocol.IntentEvidenceRef{RunID: review.RunID, Sequence: review.Sequence}) {
		return comparison, fmt.Errorf("comparison is not bound to the original criteria and exact reviewed target")
	}
	return comparison, nil
}

func (c *Client) goalAcceptance(ctx context.Context, g protocol.Goal, cp protocol.GoalCheckpoint, ref protocol.GoalReceiptReference) error {
	comparison, err := c.goalComparison(ctx, g, cp)
	if err != nil || !goalAccepted(comparison) {
		return fmt.Errorf("acceptance lacks a successful bound comparison: %v", err)
	}
	event, err := c.goalReceipt(ctx, ref, "acceptance_recorded")
	if err != nil {
		return err
	}
	var body struct {
		Acceptance *struct {
			ReviewSequence  uint64 `json:"review_sequence"`
			TargetSHA256    string `json:"target_sha256"`
			Source          string `json:"source"`
			HumanIdentity   string `json:"human_identity"`
			GoalID          string `json:"goal_id"`
			PolicySHA256    string `json:"policy_sha256"`
			ComparisonRunID string `json:"comparison_run_id"`
		} `json:"acceptance"`
	}
	if json.Unmarshal(goalRaw(event), &body) != nil || body.Acceptance == nil {
		return fmt.Errorf("missing original automatic acceptance")
	}
	a := body.Acceptance
	if ref.RunID != cp.Review.RunID || ref.Sequence <= cp.Review.Sequence ||
		a.ReviewSequence != cp.Review.Sequence || a.TargetSHA256 != cp.Review.TargetSHA256 ||
		a.Source != "goal_policy" || a.HumanIdentity != "unverified" || a.GoalID != g.ID ||
		a.PolicySHA256 != g.Policy.SHA256 || a.ComparisonRunID != cp.Comparison {
		return fmt.Errorf("acceptance does not prove this goal's automatic decision and exact target")
	}
	return nil
}

func goalLeadCut(outcome string, resumed bool) string {
	switch {
	case outcome == string(protocol.Interrupted):
		return "was interrupted"
	case resumed && outcome == string(protocol.Failed):
		return "failed"
	case resumed && outcome == string(protocol.Cancelled):
		return "was stopped"
	}
	return ""
}

const goalReportedQuality = "quality-checks"

func goalAccepted(rc protocol.IntentComparisonReceipt) bool {
	if len(rc.Comparison.Quality) != 3 || rc.Subject.State != protocol.Completed {
		return false
	}
	for _, verdict := range slices.Concat(rc.Comparison.Criteria, rc.Comparison.Quality) {
		if verdict.Verdict != "met" && verdict.ID != goalReportedQuality {
			return false
		}
	}
	return true
}

func goalRepairable(comparison protocol.IntentComparison) protocol.IntentComparison {
	comparison.Quality = slices.DeleteFunc(slices.Clone(comparison.Quality), func(v protocol.IntentVerdict) bool { return v.ID == goalReportedQuality })
	return comparison
}

func goalReportedProposals(rc protocol.IntentComparisonReceipt, checks []protocol.GoalRequiredCheck) []protocol.GoalProposal {
	var items []protocol.Proposal
	for _, verdict := range rc.Comparison.Quality {
		if verdict.ID == goalReportedQuality && verdict.Verdict != "met" {
			items = append(items, protocol.Proposal{ID: goalReportedID(checks), Title: "Strengthen the agreed checks", Detail: verdict.Reason,
				Rationale: "The closing comparison found the agreed checks " + strings.ReplaceAll(verdict.Verdict, "_", " ") +
					"; a relay may not change the checks the user pinned, so this is reported for later work instead of repaired."})
		}
	}
	if len(items) == 0 {
		return nil
	}
	return []protocol.GoalProposal{{Source: rc.Source, Items: items}}
}

const goalReportedPrefix = "agreed-checks-"

func goalReportedID(checks []protocol.GoalRequiredCheck) string {
	return fmt.Sprintf("%s%x", goalReportedPrefix, sha256.Sum256(goalRaw(checks)))[:len(goalReportedPrefix)+12]
}
