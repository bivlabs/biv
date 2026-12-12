package core

import (
	"encoding/json"
	"slices"

	"github.com/bivlabs/biv/core/internal/goals/recovery"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func workEvidenceSource(events []Event, id string) (WorkEvidenceRef, bool) {
	var start *Event
	for i, event := range events {
		if event.Kind == "tool_started" && event.ToolCall != nil && event.ToolCall.ID == id {
			if start != nil || event.ToolCall.Hosted {
				return WorkEvidenceRef{}, false
			}
			start = &events[i]
		}
	}
	if start == nil {
		return WorkEvidenceRef{}, false
	}
	result := WorkEvidenceRef{ToolCallID: id}
	var end *Event
	for i, event := range events {
		if event.Sequence <= start.Sequence {
			continue
		}
		if slices.Contains([]string{"write_file", "edit_file", "append_file"}, start.ToolCall.Name) &&
			event.Kind == "file_write_finished" && event.File != nil && event.File.ToolCallID == id {
			if end != nil || event.File.StartedSequence <= start.Sequence || event.File.StartedSequence >= event.Sequence {
				return WorkEvidenceRef{}, false
			}
			began, found := workEventAt(events, event.File.StartedSequence)
			if !found || began.Kind != "file_write_started" || began.File == nil || began.File.ToolCallID != id ||
				began.File.Path != event.File.Path || !recovery.SameEntries(began.File.Before, event.File.Before) {
				return WorkEvidenceRef{}, false
			}
			ref, err := workEventReference(began)
			if err != nil {
				return WorkEvidenceRef{}, false
			}
			result.Started, result.Kind, result.Outcome = &ref, "file_write", event.File.Outcome
			if !slices.Contains([]string{"applied", "not_applied", "unknown"}, result.Outcome) {
				return WorkEvidenceRef{}, false
			}
			end = &events[i]
		}
		if start.ToolCall.Name == "run_command" && event.Kind == "command_finished" &&
			event.Command != nil && event.Command.Receipt.ToolCallID == id &&
			event.Command.Receipt.Outcome == tools.CommandOutcomeExited && event.Command.Receipt.ExitCode != nil {
			result.Kind, result.ExitCode, result.Outcome, end = "command", event.Command.Receipt.ExitCode, "failed", &events[i]
			if *result.ExitCode == 0 {
				result.Outcome = "succeeded"
			}
		}
	}
	if end == nil && start.ToolCall.Name == "run_command" {
		for i, event := range events {
			if event.Sequence <= start.Sequence || event.Message == nil || event.Message.Role != provider.ToolRole ||
				event.Message.ToolCallID != id {
				continue
			}
			var outcome struct {
				ExitCode *int `json:"exit_code"`
			}
			if json.Unmarshal([]byte(event.Message.Content), &outcome) != nil || outcome.ExitCode == nil {
				return WorkEvidenceRef{}, false
			}
			result.Kind, result.ExitCode, result.Outcome, end = "command", outcome.ExitCode, "failed", &events[i]
			if *outcome.ExitCode == 0 {
				result.Outcome = "succeeded"
				if event.Message.IsError {
					result.Outcome = "unknown"
				}
			}
		}
	}
	if end == nil {
		return WorkEvidenceRef{}, false
	}
	ref, err := workEventReference(*end)
	result.Ref = ref
	return result, err == nil
}

func workEventAt(events []Event, sequence uint64) (Event, bool) {
	index, found := slices.BinarySearchFunc(events, sequence, func(event Event, want uint64) int {
		if event.Sequence < want {
			return -1
		}
		if event.Sequence > want {
			return 1
		}
		return 0
	})
	if !found {
		return Event{}, false
	}
	return events[index], true
}

func (e *Engine) workSelectedEventsLocked(id RunID, calls map[string]bool, owners bool) ([]Event, error) {
	active := e.runs[id]
	if active == nil || e.quarantinedRunLocked(id) {
		return nil, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.outputRedacted {
		return nil, ErrConflict
	}
	questions := map[string]bool{}
	selected := []Event{}
	err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
		keep := event.ToolCall != nil && calls[event.ToolCall.ID] ||
			event.File != nil && calls[event.File.ToolCallID] ||
			event.Command != nil && calls[event.Command.Receipt.ToolCallID] ||
			event.Message != nil && event.Message.Role == provider.ToolRole && calls[event.Message.ToolCallID]
		if event.Question != nil && calls[event.Question.ToolCallID] {
			keep, questions[event.Question.ID] = true, true
		}
		if event.Answer != nil && questions[event.Answer.QuestionID] {
			keep = true
		}
		if owners && event.Owner != nil && event.Message != nil && event.Message.Role == provider.User &&
			(event.Kind == "message" || event.Kind == "instruction_applied") {
			keep = true
		}
		if keep {
			if event.Redaction != nil {
				return ErrConflict
			}
			selected = append(selected, event)
		}
		return nil
	})
	return selected, err
}

func hostedWorkSettled(events []Event, declaration Event) bool {
	for _, call := range declaration.Message.ToolCalls {
		if !call.Hosted {
			continue
		}
		var started uint64
		results := 0
		for _, event := range events {
			if event.Sequence <= declaration.Sequence {
				continue
			}
			if event.Kind == "model_request" || event.Kind == "message" && event.Message != nil &&
				event.Message.Role == provider.Assistant {
				break
			}
			if event.Kind == "tool_started" && event.ToolCall != nil && event.ToolCall.ID == call.ID {
				if started != 0 || !event.ToolCall.Hosted || event.ToolCall.Name != call.Name {
					return false
				}
				started = event.Sequence
			}
			if event.Kind == "message" && event.Message != nil && event.Message.Role == provider.ToolRole &&
				event.Message.ToolCallID == call.ID {
				if started == 0 || event.Message.IsError {
					return false
				}
				results++
			}
		}
		if started == 0 || results != 1 {
			return false
		}
	}
	return true
}
