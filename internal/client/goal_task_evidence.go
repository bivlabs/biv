package client

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/protocol"
)

const goalTaskEvidenceField = "task_evidence"

const goalTaskEvidenceInstruction = " task_evidence holds the engine's own records of commands the relay's TASKs ran (argv, exit code, output tail), each under its own run_id. " +
	"Cite one as {run_id, sequence} when it shows a criterion, for instance a browser check; a TASK's own report or reply never counts."

const (
	goalTaskEvidencePerRun = 4
	goalTaskEvidenceLimit  = 24
	goalTaskOutputTail     = 300
)

type goalTaskCommand struct {
	RunID      string   `json:"run_id"`
	Sequence   uint64   `json:"sequence"`
	Argv       []string `json:"argv"`
	ExitCode   *int     `json:"exit_code"`
	Successful bool     `json:"successful"`
	Output     string   `json:"output_tail"`
}

func (c *Client) goalTaskEvidence(ctx context.Context, cp protocol.GoalCheckpoint, batches []goalBatch) ([]goalTaskCommand, error) {
	var out []goalTaskCommand
	seen := map[string]bool{}
	for _, batch := range batches {
		for _, task := range batch.Tasks {
			if task.RunID == "" || seen[task.RunID] || cp.Build != nil && task.RunID == cp.Build.RunID {
				continue
			}
			seen[task.RunID] = true
			run, err := c.Snapshot(ctx, task.RunID)
			if err != nil {
				return nil, err
			}
			if run.State == protocol.Running || run.Sequence == 0 {
				continue
			}
			events, err := c.intentSubjectPrefix(ctx, protocol.IntentEvidenceRef{RunID: task.RunID, Sequence: run.Sequence})
			if err != nil {
				return nil, err
			}
			commands := goalRunCommands(events, task.RunID)
			if len(commands) > goalTaskEvidencePerRun {
				commands = commands[len(commands)-goalTaskEvidencePerRun:]
			}
			out = append(out, commands...)
		}
	}
	if len(out) > goalTaskEvidenceLimit {
		out = out[len(out)-goalTaskEvidenceLimit:]
	}
	return out, nil
}

func goalRunCommands(events []protocol.Event, runID string) []goalTaskCommand {
	started := map[string]bool{}
	var out []goalTaskCommand
	for _, event := range events {
		var body struct {
			ToolCall struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"tool_call"`
			Command *struct {
				Receipt struct {
					goalCommandReceipt
					Output []byte `json:"output"`
				} `json:"receipt"`
			} `json:"command"`
		}
		if json.Unmarshal(goalRaw(event), &body) != nil {
			continue
		}
		switch {
		case event.Kind == "tool_started" && body.ToolCall.Name == "run_command":
			started[body.ToolCall.ID] = true
		case event.Kind == "command_finished" && body.Command != nil && started[body.Command.Receipt.ToolCallID]:
			receipt := body.Command.Receipt
			out = append(out, goalTaskCommand{RunID: runID, Sequence: event.Sequence, Argv: receipt.Argv, ExitCode: receipt.ExitCode,
				Successful: receipt.passed(), Output: commandOutputTail(receipt.Output, goalTaskOutputTail)})
		}
	}
	return out
}

func commandOutputTail(output []byte, n int) string {
	if len(output) > n {
		output = output[len(output)-n:]
		for len(output) > 0 && !utf8.Valid(output) {
			output = output[1:]
		}
	}
	return string(output)
}
