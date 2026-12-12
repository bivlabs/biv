package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func processDefinitions() []provider.Tool {
	return []provider.Tool{
		{Name: "process_start", Description: "Start a bounded pipe process, or an explicit macOS PTY with pty=true and cols/rows. It survives observer disconnect; set keep=true only when the owner or later work needs it after this work ends. PTY dimensions are required; pipe processes omit them. Keep request_id stable for retransmission.", Parameters: json.RawMessage(`{"type":"object","properties":{"request_id":{"type":"string"},"argv":{"type":"array","items":{"type":"string"},"minItems":1},"timeout_seconds":{"type":"integer","minimum":1,"maximum":86400,"description":"Seconds before the process is stopped; without it the process runs until it exits or is cancelled."},"keep":{"type":"boolean"},"pty":{"type":"boolean"},"cols":{"type":"integer","minimum":1,"maximum":500},"rows":{"type":"integer","minimum":1,"maximum":200}},"required":["request_id","argv"],"additionalProperties":false}`)},
		{Name: "process_read", Description: "Read process state and output events after a caller-owned sequence cursor. Event data is base64.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"after":{"type":"integer","minimum":0}},"required":["id","after"],"additionalProperties":false}`)},
		{Name: "process_wait", Description: "Wait for this session's process to terminate, bounded by the current run deadline; return state and events after the cursor.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"after":{"type":"integer","minimum":0}},"required":["id","after"],"additionalProperties":false}`)},
		{Name: "process_input", Description: "Queue literal text and optional EOF to this session's process stdin. Reuse request_id only for an identical input.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"request_id":{"type":"string"},"text":{"type":"string"},"eof":{"type":"boolean"}},"required":["id","request_id","text","eof"],"additionalProperties":false}`)},
		{Name: "process_cancel", Description: "Request termination of this session's process group. Read or wait for the observed terminal result.", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`)},
	}
}

type processArguments = struct {
	ID        string `json:"id"`
	Ref       string `json:"ref,omitempty"`
	After     uint64 `json:"after,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Text      string `json:"text,omitempty"`
	EOF       bool   `json:"eof,omitempty"`
}

func (e Executor) process(ctx context.Context, call provider.ToolCall) (string, error) {
	if call.Name == "process_start" {
		var request processes.Start
		if err := decode(call.Arguments, &request); err != nil {
			return "", err
		}
		if request.Label != "" && !e.LoopTools {
			return "", fmt.Errorf("%w: unknown argument label", ErrArguments)
		}
		if err := e.blocked(request.Argv); err != nil {
			return "", err
		}
		record, err := e.Processes.StartFitted(ctx, e.ProcessOwner, request)
		if err != nil {
			var launchError *execenv.LaunchError
			if errors.As(err, &launchError) {
				data, encodeErr := json.Marshal(struct {
					ExitCode    *int                 `json:"exit_code"`
					LaunchError *execenv.LaunchError `json:"launch_error"`
				}{nil, launchError})
				return string(data), errors.Join(err, encodeErr)
			}
			return "", err
		}
		data, err := json.Marshal(record)
		return string(data), err
	}
	var args processArguments
	if err := decode(call.Arguments, &args); err != nil {
		return "", err
	}
	if args.Ref != "" {
		if !e.LoopTools || args.ID != "" || call.Name != "process_read" && call.Name != "process_wait" && call.Name != "process_cancel" {
			return "", fmt.Errorf("%w: ref names a process only for process_read, process_wait or process_cancel, in place of id", ErrArguments)
		}
		id, unresolved, err := e.processReference(args.Ref)
		if id == "" {
			return unresolved, err
		}
		args.ID = id
	}
	view, changed, err := e.Processes.Snapshot(args.ID, args.After)
	if err != nil {
		return "", err
	}
	if view.Process.Owner.SessionID != e.ProcessOwner.SessionID {
		return "", ErrPermission
	}
	switch call.Name {
	case "process_input":
		if err := e.blockedInput(view.Process.Request.Argv, args.Text); err != nil {
			return "", err
		}
		receipt, err := e.Processes.Write(ctx, args.ID, processes.Input{RequestID: args.RequestID, Data: []byte(args.Text), EOF: args.EOF})
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(receipt)
		return string(data), err
	case "process_cancel":
		if e.LoopTools && view.Process.State != processes.Running {
			data, err := json.Marshal(struct {
				CancelRequested bool             `json:"cancel_requested"`
				Process         processes.Record `json:"process"`
			}{false, view.Process})
			return string(data), err
		}
		if err := e.Processes.Cancel(args.ID); err != nil {
			return "", err
		}
		return `{"cancel_requested":true}`, nil
	case "process_wait":
		for view.Process.State == processes.Running {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-changed:
			}
			view, changed, err = e.Processes.Snapshot(args.ID, args.After)
			if err != nil {
				return "", err
			}
		}
	case "process_read":
	default:
		return "", ErrArguments
	}
	data, err := json.Marshal(view)
	return string(data), err
}
