package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/goals/progress"
	"github.com/bivlabs/biv/core/internal/tools"
)

var ErrGoalStop = progress.ErrGoalStop

const (
	GoalStopRepeatedFailure     = progress.GoalStopRepeatedFailure
	GoalStopNoProgress          = progress.GoalStopNoProgress
	GoalStopBeyondIntent        = progress.GoalStopBeyondIntent
	GoalStopConsequentialAction = progress.GoalStopConsequentialAction
	GoalStopPolicyError         = progress.GoalStopPolicyError
)

var goalHoldCodes = []string{GoalStopBeyondIntent, GoalStopConsequentialAction, GoalStopPolicyError}

type GoalCheck = progress.Check
type GoalProgress = progress.Progress

type goalCheckpointSeen struct {
	progress.Observation
	err error
}

func commandPassed(receipt tools.CommandReceipt) bool {
	return receipt.Outcome == "exited" && receipt.ExitCode != nil && *receipt.ExitCode == 0 &&
		receipt.OutputState == "complete" && receipt.DroppedBytes == 0
}

func (e *Engine) seeGoalCheckpoint(goal Goal, output []byte) *goalCheckpointSeen {
	var decision GoalDecision
	if decodeRunTool(output, &decision) != nil || !decision.Repair {
		return nil
	}
	seen := &goalCheckpointSeen{Observation: progress.Observation{At: time.Now().UTC()}}
	type entry struct {
		Check       GoalCheck `json:"check"`
		Outcome     string    `json:"outcome"`
		ExitCode    *int      `json:"exit_code"`
		OutputState string    `json:"output_state"`
		Output      string    `json:"output_sha256"`
	}
	var entries []entry
	for _, ref := range decision.FailedChecks {
		run, event, err := e.Event(ref.RunID, ref.Sequence)
		if err != nil || event.Kind != "command_finished" || event.Command == nil ||
			run.Request.Goal == nil || run.Request.Goal.ID != goal.ID {
			seen.err = fmt.Errorf("%w: failed checks must name command_finished events of this goal's runs", ErrInvalid)
			return seen
		}
		receipt := event.Command.Receipt
		if commandPassed(receipt) {
			seen.err = fmt.Errorf("%w: cited check %q passed", ErrInvalid, strings.Join(receipt.Argv, " "))
			return seen
		}
		check := GoalCheck{Argv: slices.Clone(receipt.Argv), CWD: receipt.CWD}
		if !slices.ContainsFunc(seen.Failed, check.Same) {
			failed := check
			failed.FirstError = progress.FirstErrorLine(receipt.Output)
			seen.Failed = append(seen.Failed, failed)
		}
		entries = append(entries, entry{Check: check, Outcome: receipt.Outcome, ExitCode: receipt.ExitCode,
			OutputState: receipt.OutputState, Output: fmt.Sprintf("%x", sha256.Sum256(receipt.Output))})
	}
	for _, id := range decision.AdviceRuns {
		run, _, err := e.Status(id)
		if err != nil || run.Request.Goal == nil || run.Request.Goal.ID != goal.ID || run.State != Completed ||
			run.Request.AllowWrite || run.Request.AllowExec || slices.ContainsFunc(seen.Advice, func(a progress.Advice) bool { return a.Run == id }) {
			seen.err = fmt.Errorf("%w: advice runs must be distinct completed read-only runs of this goal", ErrInvalid)
			return seen
		}
		seen.Advice = append(seen.Advice, progress.Advice{Run: id, Created: run.CreatedAt})
	}
	if len(entries) > 0 {
		slices.SortFunc(entries, func(a, b entry) int {
			return strings.Compare(strings.Join(a.Check.Argv, "\x00")+"\x00"+a.Check.CWD, strings.Join(b.Check.Argv, "\x00")+"\x00"+b.Check.CWD)
		})
		raw, err := json.Marshal(entries)
		if err != nil {
			seen.err = err
			return seen
		}
		seen.Evidence = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	if scope := goal.Spec.Template.Evidence; scope != nil {
		ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
		observation, err := captureWorkspace(ctx, e.config.Directory, goal.Spec.Template, true)
		cancel()
		if err == nil && observation.Complete {
			seen.Workspace = observation.SHA256
		}
	}
	return seen
}

func goalCheckpoint(goal Goal, seen goalCheckpointSeen) (*GoalProgress, error) {
	if seen.err != nil {
		return goal.Progress, seen.err
	}
	at := ""
	if goal.LastResult != nil {
		at = goal.LastResult.OperationID
	}
	return progress.Checkpoint(goal.Progress, at, seen.Observation)
}

func firstGoalBuildLocked(goal *goalJournal, runs map[RunID]*activeRun, graphs map[string]*graphRun, quarantined func(RunID) bool, request Request) (Run, *journal, error) {
	if goal == nil {
		return Run{}, nil, ErrGoalNotFound
	}
	for _, reserved := range goal.events {
		if reserved.Spend == nil || reserved.Spend.Resource != "run" {
			continue
		}
		active := runs[reserved.Spend.RunID]
		if active == nil {
			if quarantined(reserved.Spend.RunID) {
				return Run{}, nil, ErrQuarantined
			}
			continue
		}
		prior, _ := active.journal.state()
		if prior.Request.Goal == nil || prior.Request.Goal.ID != request.Goal.ID ||
			prior.Request.Goal.Purpose != "" || prior.Request.Mode != "work" ||
			prior.Request.Intent == nil || request.Intent == nil || *prior.Request.Intent != *request.Intent {
			continue
		}
		if prior.TaskRequest != nil && strings.HasPrefix(prior.TaskRequest.RequestID, "graph:") && graphs[prior.TeamID] == nil {
			continue
		}
		return prior, active.journal, nil
	}
	return Run{}, nil, nil
}

func (e *Engine) goalEvidenceAnchorLocked(request *Request) (*Event, error) {
	if request.Goal == nil || request.Goal.Purpose != "" || request.Mode != "work" ||
		request.Evidence == nil || request.Evidence.GraphPlan == nil {
		return nil, nil
	}
	prior, j, err := firstGoalBuildLocked(e.goals[request.Goal.ID], e.runs, e.graphs, e.quarantinedRunLocked, *request)
	if err != nil || j == nil {
		return nil, err
	}
	if prior.Request.RequestID == request.RequestID {
		return nil, nil
	}
	scope := prior.Request.Evidence
	if scope == nil || scope.TemplateSHA256 != request.Evidence.TemplateSHA256 ||
		!reflect.DeepEqual(scope.GraphPlan, request.Evidence.GraphPlan) {
		return nil, fmt.Errorf("%w: evidence plan differs from the first Work; a new pinned plan is required before effects", ErrConflict)
	}
	for _, selected := range request.Evidence.Paths {
		if !slices.ContainsFunc(scope.Paths, func(root string) bool {
			return root == "." || root == selected || strings.HasPrefix(selected, root+"/")
		}) {
			return nil, fmt.Errorf("%w: input %q is outside the first Work baseline; a new pinned plan is required before effects", ErrConflict, selected)
		}
	}
	normalized, err := evidence.Normalize(*scope)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.outputRedacted {
		return nil, fmt.Errorf("%w: first Work baseline is redacted", ErrConflict)
	}
	sequence := j.index.baseline
	var event Event
	if sequence != 0 {
		event, err = j.eventLocked(sequence)
	}
	if err != nil {
		return nil, err
	}
	if sequence == 0 || event.Workspace == nil || !event.Workspace.Complete {
		return nil, fmt.Errorf("%w: first Work has no complete committed baseline; wait for its baseline or admit a new plan before effects", ErrConflict)
	}
	request.Evidence = &normalized
	return &event, nil
}

func bindBuildEvidenceLocked(anchor func(*Request) (*Event, error), request Request) (Request, error) {
	if request.Mode != "work" || request.Evidence == nil || request.Evidence.GraphPlan == nil {
		return request, nil
	}
	scope, err := evidence.Resolve(*request.Evidence, nil, nil, true)
	if err != nil {
		return Request{}, fmt.Errorf("%w: Work evidence plan: %w", ErrInvalid, err)
	}
	request.Evidence = &scope
	if _, err := anchor(&request); err != nil {
		return Request{}, err
	}
	return request, nil
}

func prepareGoalBuildEvidenceLocked(anchor func(*Request) (*Event, error), op GoalOperation) (GoalOperation, error) {
	var request Request
	if err := decodeRunTool(op.Payload, &request); err != nil {
		return op, err
	}
	request, err := bindBuildEvidenceLocked(anchor, request)
	if err != nil {
		return op, err
	}
	op.Payload, err = json.Marshal(request)
	return op, err
}
