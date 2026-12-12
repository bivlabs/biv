package client

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/protocol"
)

func goalCheckCommands(required []protocol.GoalRequiredCheck) []protocol.GoalCheckCommand {
	var commands []protocol.GoalCheckCommand
	for _, check := range required {
		if !slices.ContainsFunc(commands, func(c protocol.GoalCheckCommand) bool { return slices.Equal(c.Argv, check.Argv) }) {
			commands = append(commands, protocol.GoalCheckCommand{Argv: slices.Clone(check.Argv)})
		}
	}
	return commands
}

const GoalCheckReruns = 2

const goalUndecidableReason = "the checks could not be judged: the files changed while they ran"

func goalUndecidable(g protocol.Goal, cp *protocol.GoalCheckpoint) (protocol.GoalDecision, error) {
	if cp.Build == nil {
		return protocol.GoalDecision{}, fmt.Errorf("an undecidable check has no Work to check again")
	}
	if cp.CheckReruns >= GoalCheckReruns {
		if g.LastResult == nil || g.LastResult.Kind != "hold" {
			cp.CheckNote = fmt.Sprintf("%s, also after running them again %d times", goalUndecidableReason, cp.CheckReruns)
			return goalHold(g, *cp, cp.CheckNote, false), nil
		}
		cp.CheckReruns = 0
	}
	cp.CheckReruns++
	cp.CheckNote = fmt.Sprintf("%s; running them again (%d of %d)", goalUndecidableReason, cp.CheckReruns, GoalCheckReruns)
	checks := cp.Checks
	if cp.Stage == "batch-checking" {
		checks = goalStepChecks(cp.Checks, cp.BatchStep)
	}
	return goalPropose(g, cp, cp.Stage, "check", protocol.GoalCheckOperation{
		RunID: cp.Build.RunID, Checks: goalCheckCommands(checks)}, false), nil
}

func (c *Client) goalChecked(ctx context.Context, g protocol.Goal, cp *protocol.GoalCheckpoint, result protocol.GoalOperationResult) (protocol.GoalDecision, error) {
	var receipt struct {
		RunID    string         `json:"run_id"`
		Sequence uint64         `json:"sequence"`
		State    protocol.State `json:"state"`
	}
	if json.Unmarshal(result.Receipt, &receipt) != nil || receipt.State != protocol.Completed || cp.Build == nil {
		return protocol.GoalDecision{}, fmt.Errorf("the engine's check run did not complete")
	}
	ref := protocol.IntentEvidenceRef{RunID: receipt.RunID, Sequence: receipt.Sequence}
	events, err := c.goalCheckRun(ctx, g, *cp, ref, result.OperationID)
	if err != nil {
		return protocol.GoalDecision{}, err
	}
	cp.CheckRun = &ref
	checks, err := selectGoalChecks(events, cp.Checks)
	if err != nil {
		return c.goalRepair(ctx, g, cp, goalCheckFailures(events, cp.Checks), failedGoalChecks(events, cp.Checks), failedGoalCommands(events, cp.Checks))
	}
	cp.SelectedChecks = checks
	return goalPropose(g, cp, "reviewing", "review", protocol.GoalReviewOperation{RunID: cp.Build.RunID, Checks: checks}, false), nil
}

func (c *Client) goalCheckRun(ctx context.Context, g protocol.Goal, cp protocol.GoalCheckpoint, ref protocol.IntentEvidenceRef, operation string) ([]protocol.Event, error) {
	run, err := c.Snapshot(ctx, ref.RunID)
	if err != nil {
		return nil, err
	}
	var header struct {
		Request     protocol.Request `json:"request"`
		ParentRunID string           `json:"parent_run_id"`
	}
	if err := json.Unmarshal(goalRaw(run), &header); err != nil {
		return nil, err
	}
	r := header.Request
	argv := func(commands []protocol.GoalCheckCommand) [][]string {
		var out [][]string
		for _, command := range commands {
			out = append(out, command.Argv)
		}
		return out
	}
	if run.State != protocol.Completed || ref.Sequence == 0 || ref.Sequence > run.Sequence || header.ParentRunID != "" ||
		r.Goal == nil || r.Goal.ID != g.ID || operation != "" && r.Goal.OperationID != operation ||
		r.Goal.Purpose != protocol.GoalCheckPurpose || cp.Build == nil || r.Goal.CheckOf != cp.Build.RunID ||
		r.Workspace != g.Spec.Template.Workspace ||
		!slices.EqualFunc(argv(r.Checks), argv(goalCheckCommands(cp.Checks)), slices.Equal) {
		return nil, fmt.Errorf("check result is unfinished or belongs to a different admission")
	}
	events, err := c.intentSubjectPrefix(ctx, ref)
	if err != nil {
		return nil, err
	}
	started := map[uint64]bool{}
	for _, event := range events {
		switch event.Kind {
		case "command_started":
			started[event.Sequence] = true
		case "command_finished":
			var body struct {
				Command *struct {
					StartedSequence uint64 `json:"started_sequence"`
				} `json:"command"`
			}
			if json.Unmarshal(goalRaw(event), &body) != nil || body.Command == nil || !started[body.Command.StartedSequence] {
				return nil, fmt.Errorf("an engine check result has no matching start")
			}
			delete(started, body.Command.StartedSequence)
		}
	}
	if len(started) != 0 {
		return nil, fmt.Errorf("an engine check started without a recorded end")
	}
	return events, nil
}

func goalCheckFailures(events []protocol.Event, required []protocol.GoalRequiredCheck) string {
	var b strings.Builder
	b.WriteString("Biv Core ran the pinned checks itself after this Work; these did not pass:\n")
	seen := map[string]bool{}
	for _, check := range required {
		key := strings.Join(check.Argv, "\x00")
		last, receipt, err := lastGoalCheck(events, check)
		if seen[key] || err == nil && last.Sequence != 0 && receipt.passed() {
			continue
		}
		seen[key] = true
		fmt.Fprintf(&b, "- %s: ", strings.Join(check.Argv, " "))
		switch {
		case err != nil || last.Sequence == 0:
			b.WriteString("no result\n")
			continue
		case receipt.Outcome == "launch_failed":
			b.WriteString("could not start\n")
		case receipt.Outcome == "exited" && receipt.ExitCode != nil && *receipt.ExitCode != 0:
			fmt.Fprintf(&b, "exit %d\n", *receipt.ExitCode)
		case receipt.Outcome == "exited":
			b.WriteString("output incomplete\n")
		default:
			fmt.Fprintf(&b, "%s\n", receipt.Outcome)
		}
		b.WriteString(goalOutputTail(last))
	}
	return b.String()
}

func goalOutputTail(event protocol.Event) string {
	var body struct {
		Command struct {
			Receipt struct {
				Output []byte `json:"output"`
			} `json:"receipt"`
		} `json:"command"`
	}
	if json.Unmarshal(goalRaw(event), &body) != nil {
		return ""
	}
	output := body.Command.Receipt.Output
	if len(output) > 4<<10 {
		output = output[len(output)-4<<10:]
		for len(output) > 0 && !utf8.RuneStart(output[0]) {
			output = output[1:]
		}
	}
	lines := strings.Split(strings.TrimRight(strings.ToValidUTF8(string(output), ""), "\n"), "\n")
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	var b strings.Builder
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			b.WriteString("    " + line + "\n")
		}
	}
	return b.String()
}

const goalEngineChecksField = "engine_checks"

const goalEngineChecksInstruction = " engine_checks holds the engine's own results of the relay's batch checks, each under its own run_id. " +
	"Besides subject events you may cite one of them, or one of the review's checks, as {run_id, sequence}, " +
	"for instance to show that a criterion held at the step it was checked."

type goalEngineCheck struct {
	RunID      string `json:"run_id"`
	Sequence   uint64 `json:"sequence"`
	Successful bool   `json:"successful"`
	Excerpt    string `json:"excerpt"`
	Truncated  bool   `json:"excerpt_truncated"`
}

func (c *Client) goalEngineChecks(ctx context.Context, cp protocol.GoalCheckpoint) ([]goalEngineCheck, error) {
	var out []goalEngineCheck
	for _, ref := range cp.BatchChecks {
		events, err := c.intentSubjectPrefix(ctx, ref)
		if err != nil {
			return nil, err
		}
		for _, event := range events {
			var body struct {
				Command *struct {
					Receipt goalCommandReceipt `json:"receipt"`
				} `json:"command"`
			}
			raw := goalRaw(event)
			if event.Kind != "command_finished" || json.Unmarshal(raw, &body) != nil || body.Command == nil {
				continue
			}
			excerpt, truncated := raw, len(raw) > 1024
			if truncated {
				excerpt = raw[:1024]
				for !utf8.Valid(excerpt) {
					excerpt = excerpt[:len(excerpt)-1]
				}
			}
			out = append(out, goalEngineCheck{RunID: ref.RunID, Sequence: event.Sequence, Successful: body.Command.Receipt.passed(),
				Excerpt: string(excerpt), Truncated: truncated})
		}
	}
	return out, nil
}
