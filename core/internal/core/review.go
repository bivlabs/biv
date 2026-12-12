package core

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/tools"
)

type CheckRef struct {
	RunID    RunID  `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type ReviewRequest struct {
	RequestID string     `json:"request_id"`
	Checks    []CheckRef `json:"checks"`
}

type ReviewCheck struct {
	Reference CheckRef             `json:"reference"`
	Binding   string               `json:"binding"`
	Receipt   tools.CommandReceipt `json:"receipt"`
}

type ReviewRecord struct {
	RequestID        string               `json:"request_id"`
	BaselineSequence uint64               `json:"baseline_sequence"`
	Target           evidence.Observation `json:"target"`
	Diff             evidence.Comparison  `json:"diff"`
	Checks           []ReviewCheck        `json:"checks"`
}

type AcceptanceRequest struct {
	RequestID      string `json:"request_id"`
	ReviewSequence uint64 `json:"review_sequence"`
}

type AcceptanceRecord struct {
	RequestID       string `json:"request_id"`
	ReviewSequence  uint64 `json:"review_sequence"`
	TargetSHA256    string `json:"target_sha256"`
	Source          string `json:"source"`
	HumanIdentity   string `json:"human_identity"`
	GoalID          string `json:"goal_id,omitempty"`
	PolicySHA256    string `json:"policy_sha256,omitempty"`
	ComparisonRunID RunID  `json:"comparison_run_id,omitempty"`
}

func (e *Engine) Review(ctx context.Context, id RunID, input ReviewRequest) (Event, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reviewLocked(ctx, id, input)
}

func (e *Engine) reviewLocked(ctx context.Context, id RunID, input ReviewRequest) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if !safeID.MatchString(input.RequestID) || len(input.Checks) > 64 {
		return Event{}, fmt.Errorf("%w: invalid review request ID or more than 64 checks", ErrInvalid)
	}
	checks := append([]CheckRef(nil), input.Checks...)
	sort.Slice(checks, func(i, k int) bool {
		a, b := checks[i], checks[k]
		if (a.RunID == id) != (b.RunID == id) {
			return a.RunID == id
		}
		if a.RunID != b.RunID {
			return a.RunID < b.RunID
		}
		return a.Sequence < b.Sequence
	})
	for i, ref := range checks {
		if !safeID.MatchString(string(ref.RunID)) || ref.Sequence == 0 || i > 0 && ref == checks[i-1] {
			return Event{}, fmt.Errorf("%w: checks must be distinct command_finished events of this run or of a check run made for it", ErrInvalid)
		}
	}
	if e.closed {
		return Event{}, ErrClosed
	}
	active, ok := e.runs[id]
	if !ok {
		if e.quarantinedRunLocked(id) {
			return Event{}, ErrQuarantined
		}
		return Event{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	run, baselineSequence := j.run, j.index.baseline
	previous, found, err := j.receiptLocked("review", input.RequestID)
	j.mu.Unlock()
	if err != nil {
		return Event{}, err
	}
	if found {
		prior := make([]CheckRef, 0, len(previous.Review.Checks))
		for _, check := range previous.Review.Checks {
			prior = append(prior, check.Reference)
		}
		if len(prior) != len(checks) || len(checks) > 0 && !reflect.DeepEqual(prior, checks) {
			return Event{}, fmt.Errorf("%w: review request ID reused with different checks", ErrConflict)
		}
		return previous, nil
	}
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return Event{}, err
	}
	var baseline *evidence.Observation
	if baselineSequence != 0 {
		j.mu.Lock()
		event, err := j.eventLocked(baselineSequence)
		j.mu.Unlock()
		if err != nil {
			return Event{}, err
		}
		baseline = event.Workspace
	}
	if baseline == nil || !baseline.Complete || run.Request.Evidence == nil {
		return Event{}, fmt.Errorf("%w: this run has no complete pre-execution baseline", ErrConflict)
	}
	if err := e.reviewIdleLocked(run); err != nil {
		return Event{}, err
	}
	selected := make([]*CommandEvidence, 0, len(checks))
	undecidable := make([]bool, len(checks))
	for i, ref := range checks {
		source, last := j, run.Sequence
		if ref.RunID != id {
			checkRun, checkJournal, err := checkRunForLocked(e.runs[ref.RunID], e.quarantinedRunLocked, run, ref.RunID)
			if err != nil {
				return Event{}, err
			}
			source, last = checkJournal, checkRun.Sequence
			tree, err := checkTreeOf(checkJournal)
			if err != nil {
				return Event{}, err
			}
			undecidable[i] = tree != nil && tree.Verdict != CheckTreeUnchanged
		}
		if ref.Sequence > last {
			return Event{}, fmt.Errorf("%w: check event does not exist", ErrInvalid)
		}
		source.mu.Lock()
		event, err := source.eventLocked(ref.Sequence)
		source.mu.Unlock()
		if err != nil {
			return Event{}, err
		}
		if event.Kind != "command_finished" || event.Command == nil {
			return Event{}, fmt.Errorf("%w: selected event is not a command result", ErrInvalid)
		}
		selected = append(selected, event.Command)
	}
	target, err := captureWorkspace(ctx, e.config.Directory, run.Request, true)
	if err != nil {
		return Event{}, err
	}
	diff, err := evidence.CompareStored(ctx, filepath.Join(e.config.Directory, "evidence-manifests"), *baseline, target)
	if err != nil {
		return Event{}, err
	}
	review := ReviewRecord{RequestID: input.RequestID, BaselineSequence: baselineSequence,
		Target: target, Diff: diff, Checks: make([]ReviewCheck, 0, len(checks))}
	for i, command := range selected {
		binding := "unknown"
		if undecidable[i] {
			binding = CheckTreeUndecidable
		} else if command.Before.Complete && command.After != nil && command.After.Complete && target.Complete {
			switch {
			case !sameObservation(command.Before, *command.After):
				binding = "changed_during_command"
			case sameObservation(*command.After, target):
				binding = "same_observed_state"
			default:
				binding = "stale"
			}
		}
		review.Checks = append(review.Checks, ReviewCheck{checks[i], binding, command.Receipt})
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.appendLocked(Event{Kind: "review_created", Review: &review})
}

func (e *Engine) Accept(ctx context.Context, id RunID, input AcceptanceRequest) (Event, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.acceptLocked(ctx, id, AcceptanceRecord{RequestID: input.RequestID,
		ReviewSequence: input.ReviewSequence, Source: "local_api", HumanIdentity: "unverified"})
}

func (e *Engine) acceptLocked(ctx context.Context, id RunID, input AcceptanceRecord) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if !safeID.MatchString(input.RequestID) || input.ReviewSequence == 0 {
		return Event{}, fmt.Errorf("%w: acceptance needs a request ID and review sequence", ErrInvalid)
	}
	if e.closed {
		return Event{}, ErrClosed
	}
	active, ok := e.runs[id]
	if !ok {
		if e.quarantinedRunLocked(id) {
			return Event{}, ErrQuarantined
		}
		return Event{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	run := j.run
	previous, found, err := j.receiptLocked("acceptance", input.RequestID)
	j.mu.Unlock()
	if err != nil {
		return Event{}, err
	}
	if found {
		a := previous.Acceptance
		if a.ReviewSequence != input.ReviewSequence || a.Source != input.Source ||
			a.GoalID != input.GoalID || a.PolicySHA256 != input.PolicySHA256 || a.ComparisonRunID != input.ComparisonRunID {
			return Event{}, fmt.Errorf("%w: acceptance request ID reused with a different review", ErrConflict)
		}
		return previous, nil
	}
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return Event{}, err
	}
	if input.ReviewSequence > run.Sequence {
		return Event{}, fmt.Errorf("%w: review event does not exist", ErrInvalid)
	}
	j.mu.Lock()
	event, err := j.eventLocked(input.ReviewSequence)
	j.mu.Unlock()
	if err != nil {
		return Event{}, err
	}
	if event.Review == nil || event.Kind != "review_created" || run.Request.Evidence == nil {
		return Event{}, fmt.Errorf("%w: review event does not exist", ErrInvalid)
	}
	review := event.Review
	if !review.Target.Complete {
		return Event{}, fmt.Errorf("%w: incomplete review target cannot be accepted", ErrConflict)
	}
	if err := e.reviewIdleLocked(run); err != nil {
		return Event{}, err
	}
	current, err := captureWorkspace(ctx, e.config.Directory, run.Request, false)
	if err != nil {
		return Event{}, err
	}
	if !sameObservation(current, review.Target) {
		return Event{}, fmt.Errorf("%w: reviewed workspace changed or is incomplete; create a new review", ErrConflict)
	}
	acceptance := input
	acceptance.TargetSHA256 = current.SHA256
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.appendLocked(Event{Kind: "acceptance_recorded", Acceptance: &acceptance})
}

func sameObservation(a, b evidence.Observation) bool {
	return a.Complete && b.Complete && a.SHA256 != "" && a.SHA256 == b.SHA256 &&
		a.PlanSHA256 == b.PlanSHA256 && a.Workspace == b.Workspace && reflect.DeepEqual(a.Scope, b.Scope)
}

func (e *Engine) reviewIdleLocked(run Run) error {
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return err
	}
	if run.State == Running || e.hasRunningDescendantLocked(run.ID) {
		return fmt.Errorf("%w: review waits for the run and its descendants to end", ErrConflict)
	}
	for _, active := range e.runs {
		other, _ := active.journal.state()
		if other.State == Running && (other.Request.AllowWrite || other.Request.AllowExec) &&
			overlapWorkspace(run.Request.Workspace, other.Request.Workspace) {
			return fmt.Errorf("%w: a workspace writer is active", ErrConflict)
		}
	}
	for _, process := range e.Processes.List() {
		if process.State == processes.Running && overlapWorkspace(run.Request.Workspace, process.Owner.Workspace) {
			return fmt.Errorf("%w: a workspace process is active", ErrConflict)
		}
	}
	return nil
}

func overlapWorkspace(a, b string) bool {
	canonical := func(path string) string {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return resolved
		}
		return filepath.Clean(path)
	}
	a, b = canonical(a), canonical(b)
	return a == b || strings.HasPrefix(a, b+string(filepath.Separator)) ||
		strings.HasPrefix(b, a+string(filepath.Separator))
}
