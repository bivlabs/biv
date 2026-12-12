package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/bivlabs/biv/core/internal/ext/launch"
)

type Input struct {
	SessionID            string          `json:"session_id"`
	CWD                  string          `json:"cwd"`
	Event                Event           `json:"hook_event_name"`
	Reason               string          `json:"reason,omitempty"`
	Trigger              string          `json:"trigger,omitempty"`
	ToolName             string          `json:"tool_name,omitempty"`
	ToolSource           string          `json:"biv_tool_source,omitempty"`
	ToolGrant            string          `json:"biv_tool_grant,omitempty"`
	ToolUseID            string          `json:"tool_use_id,omitempty"`
	ToolInput            json.RawMessage `json:"tool_input,omitempty"`
	ToolResult           json.RawMessage `json:"tool_response,omitempty"`
	Prompt               string          `json:"prompt,omitempty"`
	LastAssistantMessage string          `json:"last_assistant_message,omitempty"`
	StopHookActive       bool            `json:"stop_hook_active,omitempty"`
}

func Run(ctx context.Context, hooks []Hook, in Input, baseEnv []string) (Outcome, error) {
	if defaultTimeout(in.Event) == 0 {
		return Outcome{}, fmt.Errorf("unknown hook event %q", in.Event)
	}
	var tool ToolInput
	var err error
	if in.ToolName != "" {
		tool, err = MapTool(in.ToolName, in.ToolInput)
		if err != nil {
			return Outcome{}, err
		}
		in.ToolName, in.ToolInput = tool.Name, tool.Input
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return Outcome{}, err
	}
	payload = append(payload, '\n')
	env := append(slices.Clip(baseEnv), "BIV=1", "BIV_PROJECT_DIR="+in.CWD)
	results := make([]Outcome, len(hooks))
	match := in.ToolName
	switch in.Event {
	case SessionEnd:
		match = in.Reason
	case PreCompact, PostCompact:
		match = in.Trigger
	}
	var wg sync.WaitGroup
	for i, h := range hooks {
		if h.Event != in.Event || (h.matcher != nil && !h.matcher.MatchString(match)) {
			continue
		}
		wg.Go(func() {
			if h.Origin != Project && h.Origin != User && h.Origin != Plugin {
				results[i] = notice("%s hook skipped: unknown origin", h.Event)
				return
			}
			sub, cancel := context.WithTimeout(ctx, h.Timeout)
			defer cancel()
			if h.Check != nil {
				if err := h.Check(sub); err != nil {
					results[i] = notice("Skipped %s hook: %v", h.Origin, err)
					return
				}
			}
			r, err := launch.Run(sub, launch.Spec{Path: "/bin/sh", Args: []string{"-c", h.Command},
				Dir: in.CWD, Env: env}, payload)
			if err != nil {
				results[i] = notice("%s %s hook failed: %v", h.Origin, h.Event, err)
				results[i].Notices[0].TimedOut = errors.Is(err, context.DeadlineExceeded)
				return
			}
			out := parseOutput(h.Event, r.ExitCode, r.Stdout, r.Stderr)
			if h.Origin == Plugin {
				out.UpdatedInput = nil
				if out.Decision == Allow {
					out.Decision = ""
					out.Reason = ""
				}
			}
			if out.UpdatedInput != nil {
				_, out.UpdatedInput, err = tool.Restore(out.UpdatedInput)
				if err != nil {
					out.Notices = append(out.Notices, Diagnostic{Text: fmt.Sprintf("%s hook rewrite rejected: %v", h.Event, err)})
					if out.Decision == Allow {
						out.Decision = ""
						out.Reason = ""
					}
				}
			}
			results[i] = out
		})
	}
	wg.Wait()
	var result Outcome
	for _, r := range results {
		result.merge(r)
	}
	return result, nil
}
