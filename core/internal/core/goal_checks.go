package core

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const goalCheckPurpose = "goal_check"

func validGoalChecks(checks []GoalCheckCommand, required bool) error {
	if !required {
		if len(checks) != 0 {
			return fmt.Errorf("%w: only a goal_check run carries checks", ErrInvalid)
		}
		return nil
	}
	if len(checks) == 0 || len(checks) > 64 {
		return fmt.Errorf("%w: a goal_check run has 1 to 64 checks", ErrInvalid)
	}
	for _, check := range checks {
		size := 0
		for _, arg := range check.Argv {
			size += len(arg)
		}
		if len(check.Argv) == 0 || check.Argv[0] == "" || len(check.Argv) > 256 || size > 16<<10 ||
			check.TimeoutSeconds < 0 || check.TimeoutSeconds > tools.MaxCommandTimeout ||
			slices.ContainsFunc(check.Argv, func(arg string) bool { return !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) }) {
			return fmt.Errorf("%w: a check is a non-empty argv of at most 256 arguments and 16 KiB with a valid timeout", ErrInvalid)
		}
	}
	return nil
}

func goalCheckRequest(goal Goal, op GoalOperation, check GoalCheckOperation) (Request, error) {
	if !safeID.MatchString(string(check.RunID)) {
		return Request{}, fmt.Errorf("%w: a check names the ended goal run it checks", ErrInvalid)
	}
	if !goal.Grants.Exec || goal.Spec.Template.Evidence == nil {
		return Request{}, fmt.Errorf("%w: engine checks need the goal's exec grant and evidence scope", ErrConflict)
	}
	request := goal.Spec.Template
	request.RequestID = op.RequestID
	request.Goal = &GoalReference{ID: goal.ID, OperationID: op.ID, Purpose: goalCheckPurpose, CheckOf: check.RunID}
	request.Checks = check.Checks
	request.Mode, request.Prompt, request.Instructions = "work", "Run the agreed checks.", ""
	request.AllowWrite, request.AllowExec, request.AllowMemoryWrite = false, true, false
	pin := goal.Intent.Reference()
	request.Intent = &pin
	return ParseRequest(request)
}

func prepareGoalCheckLocked(owned goalRunLookup, graphFor func(RunID) *graphRun, goal Goal, op GoalOperation) (GoalOperation, error) {
	if goal.Spec.Template.Evidence == nil || goal.Spec.Template.Evidence.GraphPlan == nil {
		return op, nil
	}
	var request Request
	if err := decodeRunTool(op.Payload, &request); err != nil {
		return op, err
	}
	source, _, err := owned(goal, request.Goal.CheckOf)
	if err != nil {
		return op, err
	}
	request.Evidence = source.Request.Evidence
	if err = goalCheckSourceLocked(owned, graphFor, goal, request); err != nil {
		return op, err
	}
	op.Payload, err = json.Marshal(request)
	return op, err
}

func goalCheckSourceLocked(owned goalRunLookup, graphFor func(RunID) *graphRun, goal Goal, request Request) error {
	source, _, err := owned(goal, request.Goal.CheckOf)
	if err != nil {
		return err
	}
	conflict := fmt.Errorf("%w: checks run against an ended Work run of this goal with the same evidence scope", ErrConflict)
	if source.State == Running || source.Request.Goal.Purpose != "" || source.Request.Mode != "work" ||
		source.Request.Workspace != request.Workspace || source.Request.Evidence == nil || request.Evidence == nil {
		return conflict
	}
	have, err := evidence.Normalize(*source.Request.Evidence)
	if err != nil {
		return conflict
	}
	want, err := evidence.Normalize(*request.Evidence)
	if err != nil || !reflect.DeepEqual(have, want) {
		return conflict
	}
	if graph := graphFor(source.ID); graph != nil {
		for _, node := range graph.nodes {
			if node.State == GraphWaiting || node.State == GraphRunning {
				return fmt.Errorf("%w: checks of a write-scoped graph wait until every node has ended", ErrConflict)
			}
		}
	}
	return nil
}

func checkRunForLocked(active *activeRun, quarantined func(RunID) bool, reviewed Run, id RunID) (Run, *journal, error) {
	if active == nil {
		if quarantined(id) {
			return Run{}, nil, ErrQuarantined
		}
		return Run{}, nil, ErrNotFound
	}
	run, _ := active.journal.state()
	if run.Request.Goal == nil || run.Request.Goal.Purpose != goalCheckPurpose || run.Request.Goal.CheckOf != reviewed.ID ||
		reviewed.Request.Goal == nil || run.Request.Goal.ID != reviewed.Request.Goal.ID || run.State == Running {
		return Run{}, nil, fmt.Errorf("%w: a cited check run must be an ended check run made for the reviewed run", ErrInvalid)
	}
	return run, active.journal, nil
}

func (e *Engine) runChecks(ctx context.Context, j *journal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	run, _ := j.state()
	if err := e.captureBaseline(ctx, j, run); err != nil {
		return err
	}
	request := run.Request
	message := provider.Message{Role: provider.User, Content: request.Prompt}
	if err := j.append(Event{Kind: "message", Message: &message}); err != nil {
		return err
	}
	e.mu.Lock()
	barrier := e.scopedGraphOfLocked(request.Goal.CheckOf) != nil
	e.mu.Unlock()
	var before evidence.Observation
	if barrier {
		var err error
		if before, err = checkTreeCapture(ctx, request, e.config.Directory); err != nil {
			return err
		}
	}
	runtime, executor := e.runExecutor(ctx, j, run, request)
	bound, err := runtime.bind(executor)
	if err != nil {
		return err
	}
	for i, check := range request.Checks {
		if err := ctx.Err(); err != nil {
			return err
		}
		arguments, err := json.Marshal(struct {
			Argv    []string `json:"argv"`
			Timeout int      `json:"timeout_seconds,omitempty"`
		}{check.Argv, check.TimeoutSeconds})
		if err != nil {
			return err
		}
		call := provider.ToolCall{ID: fmt.Sprintf("check-%d", i+1), Name: "run_command", Arguments: arguments}
		if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
			return err
		}
		output, toolErr := bound.invoke(ctx, call, nil)
		result, err := toolResultMessage(call.ID, output.Output, toolErr)
		if err != nil {
			return err
		}
		if err := j.append(Event{Kind: "message", Message: &result}); err != nil {
			return err
		}
	}
	if !barrier {
		return nil
	}
	after, err := checkTreeCapture(ctx, request, e.config.Directory)
	if err != nil {
		return err
	}
	tree := CheckTree{Before: before, After: after, Verdict: CheckTreeUnchanged}
	if !sameObservation(before, after) {
		tree.Verdict = CheckTreeUndecidable
	}
	return j.append(Event{Kind: "check_tree", CheckTree: &tree})
}

func checkTreeCapture(ctx context.Context, request Request, dir string) (evidence.Observation, error) {
	observation, err := captureWorkspace(ctx, dir, request, false)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return evidence.Observation{}, ctxErr
	}
	if err != nil {
		observation.Complete, observation.SHA256 = false, ""
		observation.Problems = append(observation.Problems, err.Error())
	}
	return observation, nil
}
