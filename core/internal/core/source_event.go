package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

type SourceEventResult struct {
	RunID    RunID           `json:"run_id"`
	Sequence uint64          `json:"sequence"`
	SHA256   string          `json:"event_sha256"`
	Field    string          `json:"field"`
	Data     json.RawMessage `json:"data"`
}

func sourceEventDefinitions(request Request) []provider.Tool {
	if request.SourceRunID == "" {
		return nil
	}
	return []provider.Tool{{Name: "read_run_event",
		Description: "Read one original event or field from this request's selected source run and immutable source_sequence prefix. Use message for textual tool output, command_receipt for command outcome/output-state, review for the recorded target, or review_file with path for one exact UTF-8 file in the reviewed snapshot. The source is fixed; no arbitrary run/workspace access or live-file substitution. Cite the returned original run_id and sequence, not this reader's tool event.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"sequence":{"type":"integer","minimum":1},"field":{"type":"string","enum":["event","message","command_receipt","review","review_file"]},"path":{"type":"string"}},"required":["sequence"],"additionalProperties":false}`)}}
}

func (r runTools) readRunEvent(ctx context.Context, call provider.ToolCall) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var input struct {
		Sequence uint64 `json:"sequence"`
		Field    string `json:"field"`
		Path     string `json:"path"`
	}
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	if (input.Field == "review_file") != (input.Path != "") {
		return "", fmt.Errorf("%w: path is required only for review_file", ErrInvalid)
	}
	request := r.run.Request
	if request.SourceRunID == "" || input.Sequence == 0 || input.Sequence > request.SourceSequence {
		return "", fmt.Errorf("%w: event is outside the selected source prefix", ErrInvalid)
	}
	run, event, err := r.engine.Event(request.SourceRunID, input.Sequence)
	if err != nil {
		return "", err
	}
	if run.Request.Workspace != request.Workspace ||
		event.Sequence != input.Sequence || event.RunID != request.SourceRunID {
		return "", fmt.Errorf("%w: original source event is unavailable in this workspace", ErrInvalid)
	}
	if event.Kind == "command_output_chunk" {
		return "", fmt.Errorf("%w: select a finalized read_command_output reference", ErrInvalid)
	}
	original, err := json.Marshal(event)
	if err != nil {
		return "", err
	}
	if input.Field == "" {
		input.Field = "event"
	}
	data := json.RawMessage(original)
	if input.Field != "event" {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(original, &fields); err != nil {
			return "", err
		}
		switch input.Field {
		case "message", "review":
			data = fields[input.Field]
		case "review_file":
			review := event.Review
			if review == nil || !review.Target.Complete {
				return "", fmt.Errorf("%w: source has no complete reviewed snapshot", ErrInvalid)
			}
			data = nil
			for _, entry := range review.Target.Entries {
				if entry.Path != input.Path {
					continue
				}
				if entry.Kind != "file" || int64(len(entry.Content)) != entry.Size ||
					!utf8.Valid(entry.Content) || fmt.Sprintf("%x", sha256.Sum256(entry.Content)) != entry.SHA256 {
					return "", fmt.Errorf("%w: reviewed file has no complete UTF-8 content", ErrInvalid)
				}
				data, err = json.Marshal(struct {
					Path   string `json:"path"`
					SHA256 string `json:"sha256"`
					Text   string `json:"text"`
				}{entry.Path, entry.SHA256, string(entry.Content)})
				if err != nil {
					return "", err
				}
				break
			}
		case "command_receipt":
			var command struct {
				Receipt json.RawMessage `json:"receipt"`
			}
			if json.Unmarshal(fields["command"], &command) != nil {
				return "", fmt.Errorf("%w: source event has no command receipt", ErrInvalid)
			}
			data = command.Receipt
		default:
			return "", fmt.Errorf("%w: unsupported source event field", ErrInvalid)
		}
		if len(data) == 0 || string(data) == "null" {
			return "", fmt.Errorf("%w: selected source field is absent", ErrInvalid)
		}
	}
	result := SourceEventResult{request.SourceRunID, input.Sequence, fmt.Sprintf("%x", sha256.Sum256(original)), input.Field, data}
	encoded, err := encodeRunTool(result, nil)
	if err == nil && len(encoded) > 128<<10 {
		return "", fmt.Errorf("%w: selected source exceeds 128 KiB; select a narrower field", ErrContextLimit)
	}
	return encoded, err
}
