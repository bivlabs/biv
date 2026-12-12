package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/goals/recovery"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
)

func recoverySourceIDsLocked(runs map[RunID]*activeRun, descendant func(RunID, RunID) bool, j *goalJournal, reviewID string) []RunID {
	root := j.goal.UncertainRun
	set := map[RunID]bool{}
	if record, _, exists := j.recoveryRecord(reviewID); exists {
		root = record.Review.UncertainRun
		for _, source := range record.Binding.Runs {
			set[source.RunID] = true
		}
	}
	if root != "" {
		set[root] = true
		for id, active := range runs {
			run, _ := active.journal.state()
			if id == root || run.RootRunID == root || descendant(id, root) {
				set[id] = true
			}
		}
	}
	ids := make([]RunID, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (e *Engine) recoveryGrants(ctx context.Context, id, reviewID string, access GoalRecoveryAccess) (map[RunID]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, ErrClosed
	}
	j := e.goals[id]
	if j == nil {
		e.mu.Unlock()
		return nil, ErrGoalNotFound
	}
	ids := recoverySourceIDsLocked(e.runs, e.descendantLocked, j, reviewID)
	e.mu.Unlock()
	grants := make(map[RunID]bool, len(ids))
	for _, source := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if access.Run != nil && !access.Run(source) {
			return nil, ErrGoalRecoveryPermission
		}
		grants[source] = true
	}
	return grants, nil
}

func checkRecoveryGrantsLocked(ids []RunID, grants map[RunID]bool) error {
	for _, id := range ids {
		if !grants[id] {
			return ErrGoalRecoveryPermission
		}
	}
	return nil
}

func recoveryRunLocked(owned goalRunLookup, requests map[string]RunID, goal Goal) (Run, error) {
	stale := func() (Run, error) {
		return Run{}, recoveryConflict("recovery_review_stale", "The interrupted operation no longer has an exact recovery binding.")
	}
	op := goal.Operation
	if goal.State != GoalHeld && goal.State != GoalPaused || goal.UncertainRun == "" || op == nil ||
		op.Kind != "submit" && op.Kind != "check" || goal.LastResult == nil {
		return stale()
	}
	run, _, err := owned(goal, goal.UncertainRun)
	if err != nil {
		return Run{}, err
	}
	var request Request
	if err := decodeRunTool(op.Payload, &request); err != nil {
		return Run{}, err
	}
	if run.State != Interrupted || run.ParentRunID != "" || taskRoot(run) != run.ID ||
		run.Request.Goal.OperationID != op.ID || run.Request.RequestID != op.RequestID ||
		requests[op.RequestID] != run.ID || op.RunID != "" && op.RunID != run.ID ||
		!sameAdmissionRequest(run.Request, request) {
		return stale()
	}
	var receipt struct {
		RunID    RunID  `json:"run_id"`
		Sequence uint64 `json:"sequence"`
		State    State  `json:"state"`
	}
	result := goal.LastResult
	if result.OperationID != op.ID || result.Kind != op.Kind || result.Outcome != string(Interrupted) ||
		json.Unmarshal(result.Receipt, &receipt) != nil || receipt.RunID != run.ID ||
		receipt.State != Interrupted || receipt.Sequence == 0 || receipt.Sequence > run.Sequence {
		return stale()
	}
	return run, nil
}

func recoveryPinsLocked(intentsStore *intents.Store, policies *policy.Registry, ctx context.Context, goal Goal) error {
	intent, err := intentsStore.Get(ctx, goal.Spec.Template.Workspace, goal.Intent.Change.ID, 0)
	if err != nil {
		return err
	}
	if intent.Reference() != goal.Intent.Reference() {
		return recoveryConflict("recovery_review_stale", "The pinned intent changed; inspect the current goal before continuing.")
	}
	if _, err := policies.Get(goal.Policy.SHA256); err != nil {
		return fmt.Errorf("%w: recovery policy: %v", ErrConflict, err)
	}
	if goal.Operation != nil && goal.Operation.PolicySHA != goal.Policy.SHA256 {
		if _, err := policies.Get(goal.Operation.PolicySHA); err != nil {
			return fmt.Errorf("%w: original recovery policy: %v", ErrConflict, err)
		}
	}
	return nil
}

func sameRecoveryBinding(goal Goal, binding goalRecoveryBinding) bool {
	return goal.Operation != nil && goal.LastResult != nil &&
		reflect.DeepEqual(*goal.Operation, binding.Operation) &&
		reflect.DeepEqual(*goal.LastResult, binding.Result) &&
		goal.Intent.Reference() == binding.Intent && reflect.DeepEqual(goal.Policy, binding.Policy)
}

func observeRecoveryFiles(workspace, directory string, ctx context.Context, record *goalRecoveryRecord) (evidence.RootIdentity, error) {
	if len(record.Binding.Files) == 0 {
		record.Review.AddLimit(GoalRecoveryLimit{Kind: "no_closed_local_evidence"})
		return evidence.RootIdentity{}, nil
	}
	paths := make([]string, 0, len(record.Binding.Files))
	for _, file := range record.Binding.Files {
		paths = append(paths, file.Fact.Path)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	scope := evidence.Scope{Paths: paths, GraphPlan: &evidence.GraphPlan{RequiredInputs: slices.Clone(paths)}}
	target, root, err := evidence.CaptureBound(ctx, workspace, scope,
		filepath.Join(directory, "evidence-manifests"))
	if ctx.Err() != nil {
		return evidence.RootIdentity{}, ctx.Err()
	}
	record.Binding.Target, record.Review.Target = &target, recovery.TargetOf(&target)
	if err != nil || !target.Complete || target.Workspace != workspace || !root.Same(root) {
		record.Review.AddLimit(GoalRecoveryLimit{Kind: "incomplete_observation"})
		return root, nil
	}
	for _, file := range record.Binding.Files {
		index := slices.IndexFunc(target.Entries, func(entry evidence.Entry) bool { return entry.Path == file.Fact.Path })
		if index < 0 || !recovery.SameFile(file.After, target.Entries[index]) {
			record.Review.AddLimit(GoalRecoveryLimit{
				Kind: "file_outcome_unknown", Path: file.Fact.Path, RunID: file.Fact.RunID, Sequence: file.Fact.FinishedSequence})
			continue
		}
		record.Review.Confirmed = append(record.Review.Confirmed, file.Fact)
	}
	return root, nil
}
