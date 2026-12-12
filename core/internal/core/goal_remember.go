package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/memory"
)

func sourceIdentity(source memory.Source) memory.Source {
	source.Quote = ""
	return source
}

func validateGoalRememberLocked(ctx context.Context, j *goalJournal, owned goalRunLookup, ledger memoryReceiptReader, input GoalRememberOperation) ([]memory.ExtractionItem, bool, error) {
	goal := j.goal
	recovered := goal.Memory != nil && goal.Operation != nil && goal.Operation.Kind == "remember" &&
		goal.Memory.OperationID == goal.Operation.ID && (goal.Memory.State == "partial" || goal.Memory.State == "applied")
	if goal.Memory == nil || goal.Memory.State != "proposed" && !recovered ||
		goal.Memory.ReflectionRunID != input.ReflectionRunID || input.Source.RunID != input.ReflectionRunID {
		return nil, false, fmt.Errorf("%w: remember requires this goal's completed reflection", ErrConflict)
	}
	run, source, err := owned(goal, input.ReflectionRunID)
	if err != nil {
		return nil, false, err
	}
	if run.State != Completed || run.Request.Goal.Purpose != memoryReflectionPurpose ||
		run.Request.Goal.OperationID != goal.Memory.ReflectionOperationID {
		return nil, false, fmt.Errorf("%w: memory proposal belongs to another reflection", ErrConflict)
	}
	var reply Event
	source.mu.Lock()
	if source.index.assistant != 0 {
		reply, err = source.eventLocked(source.index.assistant)
	}
	source.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	rawRef, err := goalEventReceipt(reply)
	if err != nil {
		return nil, false, err
	}
	var ref GoalReceiptReference
	if err := json.Unmarshal(rawRef, &ref); err != nil {
		return nil, false, err
	}
	if ref != input.Source || reply.Message == nil || len(reply.Message.ToolCalls) != 0 {
		return nil, false, fmt.Errorf("%w: memory proposal source is not the exact final reply", ErrConflict)
	}
	if content := []byte(reply.Message.Content); memory.ProposalVersion(content) == memory.ExtractionVersion {
		if len(input.Changes) != 0 {
			return nil, false, fmt.Errorf("%w: typed proposals are decided by the runtime, not restated", ErrConflict)
		}
		items, _, err := memory.ParseReflectionExtraction(content)
		var invalid *memory.AARError
		return items, err == nil || errors.As(err, &invalid), err
	}
	proposal, err := memory.ParseProposal([]byte(reply.Message.Content))
	if err != nil {
		return nil, false, err
	}
	if !reflect.DeepEqual(proposal.Changes, input.Changes) {
		return nil, false, fmt.Errorf("%w: memory changes differ from the original reflection", ErrConflict)
	}
	manifest, err := reflectionRecordLocked(j)
	if err != nil {
		return nil, false, err
	}
	targets := map[memory.Key]uint64{}
	for _, target := range manifest.Targets {
		targets[target.Key] = target.Revision
	}
	sources := map[memory.Source]bool{}
	for _, source := range manifest.Sources {
		sources[sourceIdentity(source)] = true
	}
	for index, proposed := range input.Changes {
		change, _, _, err := projectMemoryAddition(ledger, ctx, goalMemoryChange(*goal.Operation, index, proposed),
			goalMemoryOrigin(goal, *goal.Operation, input.ReflectionRunID), goal.Spec.Template.Workspace)
		if err != nil {
			return nil, false, err
		}
		if !goalMemoryScope(goal, change.Key) || change.ExpectedRevision != targets[change.Key] {
			return nil, false, fmt.Errorf("%w: memory target was not in the admitted snapshot", ErrConflict)
		}
		for _, source := range change.Metadata.Sources {
			if !sources[sourceIdentity(source)] {
				return nil, false, fmt.Errorf("%w: memory source was not in the reflection input", ErrConflict)
			}
		}
	}
	return nil, false, nil
}

func goalMemoryOrigin(goal Goal, op GoalOperation, run RunID) memory.Origin {
	return memory.Origin{Kind: "goal_policy", RunID: string(run), GoalID: goal.ID, OperationID: op.ID, PolicySHA256: op.PolicySHA}
}

func goalMemoryChange(op GoalOperation, index int, proposed memory.ProposedChange) memory.Change {
	return memory.Change{Key: proposed.Key, RequestID: goals.Key("memory", op.ID, fmt.Sprint(index)),
		ExpectedRevision: proposed.ExpectedRevision, Content: proposed.Content, Retract: proposed.Retract, Metadata: proposed.Metadata}
}

func (e *Engine) rememberGoalLocked(j *goalJournal, input GoalRememberOperation) (GoalOperationResult, error) {
	op := *j.goal.Operation
	result := GoalOperationResult{OperationID: op.ID, Kind: "remember"}
	items, typed, err := validateGoalRememberLocked(e.ctx, j, e.recovery.goalRuns(e.runs), e.Memory, input)
	var invalid *memory.AARError
	if err != nil && !errors.As(err, &invalid) {
		return result, err
	}
	report := *j.goal.Memory
	report.State, report.OperationID, report.PolicySHA256 = "no_changes", op.ID, op.PolicySHA
	if typed {
		_, reply, err := extractionReplyLocked(e.runs[input.ReflectionRunID])
		if err != nil {
			return result, err
		}
		_, report.AAR, err = memory.ParseReflectionExtraction([]byte(reply))
		if err != nil && !errors.As(err, &invalid) {
			return result, err
		}
		if invalid != nil {
			report.AARError = &GoalMemoryAARError{Rule: "A1", Section: invalid.Section, Check: invalid.Check}
		}
		if err := rememberTypedLocked(e.ctx, e.recovery.goalRuns(e.runs), e.decideMemoryLocked, memoryCopiesOf(e, j.goal.Spec.Template.Workspace), j, op, input, items, &report); err != nil {
			return result, err
		}
		return finishRememberLocked(j, result, report)
	}
	report.Items = make([]GoalMemoryItem, 0, len(input.Changes))
	origin := goalMemoryOrigin(j.goal, op, input.ReflectionRunID)
	stopped, applied, uncertain := false, 0, false
	for index, proposed := range input.Changes {
		change, entry, found, err := projectMemoryAddition(e.Memory, e.ctx, goalMemoryChange(op, index, proposed),
			origin, j.goal.Spec.Template.Workspace)
		item := GoalMemoryItem{Key: change.Key, RequestID: change.RequestID, State: "not_attempted"}
		if stopped {
			report.Items = append(report.Items, item)
			continue
		}
		if err == nil && !found {
			switch {
			case !j.goal.Grants.MemoryWrite || !goalMemoryScope(j.goal, change.Key):
				err = fmt.Errorf("%w: memory write grant is no longer available", ErrConflict)
			case !time.Now().Before(j.goal.Limits.Deadline):
				err = ErrGoalBudget
			case change.Scope == "user" && !change.Retract:
				err = fmt.Errorf("%w: shared memory changes need explicit confirmation", ErrGlobalMemoryApplication)
			default:
				err = e.reflectionLearningLocked(e.ctx, j.goal.ID)
				if err == nil {
					err = checkMemorySourcesLocked(e.sourceFactsLocked, e.ctx, change)
				}
				if err == nil {
					err = checkMemoryLearningLocked(e.memoryLineageLocked().walk(e.ctx, e.Memory), e.sourceFactsLocked, change)
				}
				if err == nil {
					entry, err = e.Memory.Apply(e.ctx, change, origin)
				}
			}
		}
		if err != nil {
			stopped = true
			item.State, item.Error = "failed", memoryOutcomeError(err)
			if errors.Is(err, memory.ErrConflict) {
				item.State = "conflict"
			}
			if errors.Is(err, memory.ErrUncertain) {
				item.State = "unconfirmed"
				uncertain = true
			}
			report.Reason = memoryOutcomeError(err)
		} else {
			item.State, item.Revision = "applied", entry.Revision
			applied++
		}
		report.Items = append(report.Items, item)
	}
	switch {
	case uncertain:
		report.State = "unconfirmed"
	case stopped && applied > 0:
		report.State = "partial"
	case stopped:
		report.State = "failed"
	case applied > 0:
		report.State = "applied"
	}
	return finishRememberLocked(j, result, report)
}

func rememberTypedLocked(ctx context.Context, owned goalRunLookup, decide func(context.Context, *memoryDecider, []memory.ExtractionItem) []MemoryDecisionItem, copies memoryCopies, j *goalJournal, op GoalOperation, input GoalRememberOperation, items []memory.ExtractionItem, report *GoalMemoryReport) error {
	goal := j.goal
	manifest, err := reflectionRecordLocked(j)
	if err != nil {
		return err
	}
	frozen := map[memory.Key]uint64{}
	for _, target := range manifest.Targets {
		frozen[target.Key] = target.Revision
	}
	var aarSources map[memory.Source]bool
	if manifest.AAR {
		aarSources, err = frozenAARSources(manifest, goal.Spec.Template.Workspace)
		if err != nil {
			return err
		}
	}
	d := &memoryDecider{workspace: goal.Spec.Template.Workspace, extraction: input.ReflectionRunID, copies: copies,
		origin: goalMemoryOrigin(goal, op, input.ReflectionRunID), frozen: frozen, background: true,
		requestID: func(index, part int) string { return goals.Key("memory", op.ID, fmt.Sprint(index), fmt.Sprint(part)) },
		key: func(key memory.Key) error {
			switch {
			case !j.goal.Grants.MemoryWrite || !goalMemoryScope(j.goal, key):
				return fmt.Errorf("%w: memory write grant is no longer available", ErrConflict)
			case !time.Now().Before(j.goal.Limits.Deadline):
				return ErrGoalBudget
			}
			return nil
		},
		source: func(source memory.Source) error {
			if manifest.AAR {
				if aarSources[memory.GrantSource(source)] {
					return nil
				}
				return fmt.Errorf("%w: source was not in the frozen AAR evidence", ErrInvalid)
			}
			switch {
			case source.RunID != "":
				_, _, err := owned(goal, RunID(source.RunID))
				return err
			case source.GoalID == goal.ID, source.IntentID == goal.Intent.Change.ID && source.Revision == goal.Intent.Revision:
				return nil
			}
			return fmt.Errorf("%w: reflection source is outside its admitted evidence", ErrInvalid)
		},
		now: time.Now().UTC(), location: time.Local}
	applied, rejected := 0, 0
	report.Items = []GoalMemoryItem{}
	decisions := decide(ctx, d, items)
	counts := countDecisionItems(decisions)
	report.Counts = &counts
	for _, decided := range decisions {
		item := GoalMemoryItem{RequestID: d.requestID(decided.Index, 0), Status: decided.Status, Error: decided.Reason,
			Rule: decided.Rule, Self: decided.Self}
		if decided.Key != nil {
			item.Key = *decided.Key
		}
		switch {
		case decided.Entry != nil:
			item.State, item.Revision, item.Error = "applied", decided.Entry.Revision, ""
			applied++
		case decided.Reason == "write_unconfirmed":
			item.State, report.State = "unconfirmed", "unconfirmed"
		case decided.Reason == "not_attempted":
			item.State = "not_attempted"
		case decided.Reason == "revision_conflict":
			item.State = "conflict"
			rejected++
		default:
			item.State = "rejected"
			rejected++
		}
		if item.Error != "" && decided.Detail != "" {
			item.Error += ": " + decided.Detail
		}
		report.Items = append(report.Items, item)
	}
	switch {
	case report.State == "unconfirmed":
	case applied > 0 && rejected > 0:
		report.State, report.Reason = "partial", "some proposed changes were rejected"
	case applied > 0:
		report.State = "applied"
	case rejected > 0:
		report.State, report.Reason = "failed", "every proposed change was rejected"
	}
	return nil
}

func finishRememberLocked(j *goalJournal, result GoalOperationResult, report GoalMemoryReport) (GoalOperationResult, error) {
	next, err := j.snapshot()
	if err != nil {
		return result, err
	}
	next.Memory = &report
	result.Outcome = report.State
	if report.State == "applied" || report.State == "no_changes" {
		result.Outcome = "succeeded"
	}
	result.Error = report.Reason
	result.Receipt, err = json.Marshal(report)
	if err != nil {
		return result, err
	}
	next.Operation, next.LastResult = nil, &result
	_, err = j.append(GoalEvent{Kind: "memory_result", Goal: &next, Result: &result})
	return result, err
}

func (e *Engine) recoverGoalMemory(j *goalJournal) error {
	if j.goal.Memory == nil {
		return nil
	}
	report := *j.goal.Memory
	report.Items = append([]GoalMemoryItem(nil), report.Items...)
	var operation *GoalOperation
	pending := j.goal.Operation != nil && j.goal.Operation.Kind == "remember"
	if pending {
		operation = j.goal.Operation
	} else {
		if report.State != "unconfirmed" {
			return nil
		}
		for _, event := range j.events {
			if event.Goal != nil && event.Goal.Operation != nil &&
				event.Goal.Operation.ID == report.OperationID && event.Goal.Operation.Kind == "remember" {
				copy := *event.Goal.Operation
				operation = &copy
				break
			}
		}
	}
	if operation == nil {
		return fmt.Errorf("%w: memory recovery lost its frozen operation", ErrInvalid)
	}
	var input GoalRememberOperation
	if err := decodeRunTool(operation.Payload, &input); err != nil {
		return err
	}
	if pending {
		report.OperationID, report.PolicySHA256 = operation.ID, operation.PolicySHA
		report.Items = make([]GoalMemoryItem, len(input.Changes))
		for index, proposed := range input.Changes {
			change := goalMemoryChange(*operation, index, proposed)
			report.Items[index] = GoalMemoryItem{Key: change.Key, RequestID: change.RequestID, State: "not_attempted"}
		}
		if len(input.Changes) == 0 {
			if e.quarantinedRunLocked(input.ReflectionRunID) {
				return nil
			}
			_, reply, err := extractionReplyLocked(e.runs[input.ReflectionRunID])
			if err != nil {
				return err
			}
			if memory.ProposalVersion([]byte(reply)) == memory.ExtractionVersion {
				items, aar, err := memory.ParseReflectionExtraction([]byte(reply))
				var invalid *memory.AARError
				if err != nil && !errors.As(err, &invalid) {
					return nil
				}
				report.AAR = aar
				if invalid != nil {
					report.AARError = &GoalMemoryAARError{Rule: "A1", Section: invalid.Section, Check: invalid.Check}
				}
				report.Items = make([]GoalMemoryItem, len(items))
				decider := memoryDecider{workspace: j.goal.Spec.Template.Workspace}
				for index, item := range items {
					key, _ := decider.proposedKey(item.Change)
					report.Items[index] = GoalMemoryItem{Key: key, RequestID: goals.Key("memory", operation.ID, fmt.Sprint(index), "0"), State: "not_attempted"}
				}
			}
		}
	}
	typed := len(input.Changes) == 0
	if !typed && len(input.Changes) != len(report.Items) {
		return fmt.Errorf("%w: memory recovery item count differs", ErrInvalid)
	}
	origin := goalMemoryOrigin(j.goal, *operation, input.ReflectionRunID)
	applied := 0
	var decisions []MemoryDecisionItem
	for index := range report.Items {
		item := &report.Items[index]
		if pending || item.State == "unconfirmed" || typed && item.State == "applied" {
			var entry memory.Entry
			var found bool
			var err error
			if typed {
				entry, found, err = e.Memory.Committed(origin, item.RequestID)
			} else {
				var change memory.Change
				change, entry, found, err = projectMemoryAddition(e.Memory, e.ctx, goalMemoryChange(*operation, index, input.Changes[index]),
					origin, j.goal.Spec.Template.Workspace)
				if pending {
					item.Key = change.Key
				}
				if item.Key != change.Key || item.RequestID != change.RequestID {
					return ErrInvalid
				}
			}
			if err != nil {
				return err
			}
			if found {
				item.Key, item.State, item.Revision, item.Error = entry.Key, "applied", entry.Revision, ""
				if typed {
					item.Status, item.Self = decisionStatus(entry), selfDecision(entry)
					decisions = append(decisions, MemoryDecisionItem{Status: item.Status, Self: item.Self, Entry: &entry,
						Presumed: e.confirmationLocked(e.ctx, entry)})
				}
			} else if !pending {
				item.State, item.Error = "failed", "no committed memory receipt after restart"
			}
		}
		if item.State == "applied" {
			applied++
		}
	}
	if typed && len(decisions) > 0 {
		counts := countDecisionItems(decisions)
		report.Counts = &counts
	}
	if pending && applied == 0 {
		return nil
	}
	switch {
	case applied == len(report.Items):
		report.State, report.Reason = "applied", "committed receipts recovered after restart"
	case applied > 0:
		report.State, report.Reason = "partial", "only the recorded subset has committed receipts"
	default:
		report.State, report.Reason = "failed", "no committed memory changes"
	}
	if reflect.DeepEqual(j.goal.Memory, &report) {
		return nil
	}
	next, err := j.snapshot()
	if err != nil {
		return err
	}
	next.Memory = &report
	_, err = j.append(GoalEvent{Kind: "memory_recovered", Goal: &next})
	return err
}

func memoryOutcomeError(err error) string {
	if err == nil {
		return ""
	}
	if len(err.Error()) <= 4096 {
		return err.Error()
	}
	return "memory operation failed; the original result exceeds the display limit"
}
