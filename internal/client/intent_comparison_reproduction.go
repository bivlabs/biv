package client

import (
	"encoding/json"
	"slices"

	"github.com/bivlabs/biv/internal/protocol"
)

func reproducedCommand(events []protocol.Event, reviewData json.RawMessage, negative uint64, refs []protocol.IntentEvidenceRef) bool {
	type command struct {
		receipt  goalCommandReceipt
		raw      json.RawMessage
		sequence uint64
	}
	commands := map[uint64]command{}
	pending := map[string]command{}
	started := map[string]string{}
	for _, event := range events {
		if event.Kind != "command_finished" && event.Kind != "tool_started" && event.Kind != "message" {
			continue
		}
		var body struct {
			ToolCall struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"tool_call"`
			Command *struct {
				Receipt json.RawMessage `json:"receipt"`
			} `json:"command"`
			Message struct {
				Role       string `json:"role"`
				ToolCallID string `json:"tool_call_id"`
			} `json:"message"`
		}
		if json.Unmarshal(goalRaw(event), &body) != nil {
			return false
		}
		switch event.Kind {
		case "tool_started":
			started[body.ToolCall.ID] = body.ToolCall.Name
			delete(pending, body.ToolCall.ID)
		case "command_finished":
			if body.Command == nil {
				continue
			}
			var receipt goalCommandReceipt
			if json.Unmarshal(body.Command.Receipt, &receipt) != nil || started[receipt.ToolCallID] != "run_command" {
				continue
			}
			value := command{receipt, body.Command.Receipt, event.Sequence}
			commands[event.Sequence], pending[receipt.ToolCallID] = value, value
		case "message":
			if body.Message.Role == "tool" {
				id := body.Message.ToolCallID
				if value, found := pending[id]; found {
					commands[event.Sequence] = value
				}
				delete(pending, id)
				delete(started, id)
			}
		}
	}
	failed, found := commands[negative]
	if !found || failed.receipt.Outcome != "exited" || failed.receipt.ExitCode == nil ||
		*failed.receipt.ExitCode == 0 || failed.receipt.OutputState != "complete" || failed.receipt.DroppedBytes != 0 {
		return false
	}
	var review goalReviewBody
	if json.Unmarshal(reviewData, &review) != nil || review.Review == nil {
		return false
	}
	for _, ref := range refs {
		passed, found := commands[ref.Sequence]
		if !found || !passed.receipt.passed() || passed.sequence <= failed.sequence ||
			!slices.Equal(passed.receipt.Argv, failed.receipt.Argv) || passed.receipt.Cwd != failed.receipt.Cwd {
			continue
		}
		for _, check := range review.Review.Checks {
			if check.Reference.RunID == ref.RunID && check.Reference.Sequence == passed.sequence &&
				check.Binding == "same_observed_state" && string(check.Receipt) == string(passed.raw) {
				return true
			}
		}
	}
	return false
}
