package service

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type receiptEvidence struct {
	checks    []protocol.ReceiptCheck
	artifacts []protocol.ReceiptCheck
	repairs   []protocol.ReceiptCheck
	commands  map[string]string
	page      core.RenderedPage
}

func (f *receiptEvidence) currentChecks() []protocol.ReceiptCheck {
	return slices.Concat(f.checks, f.repairs, f.artifacts)
}

func (f *receiptEvidence) observe(ev core.Event, paths map[string]bool) {
	change := func(path string) {
		if filepath.IsLocal(path) && path != "." {
			paths[filepath.Clean(path)] = true
		}
	}
	if f.page.Observe(ev) {
		f.checks = append(f.checks, protocol.ReceiptCheck{Name: "rendered_observation", Status: protocol.CheckPassed})
	}
	switch ev.Kind {
	case "completion_verdict":
		if v := ev.CompletionVerdict; v != nil {
			facts := present.ReduceVerdict(ev)
			f.artifacts = nil
			if facts.Repair {
				f.repairs = append(f.repairs, protocol.ReceiptCheck{Name: "repair_round:" + strconv.Itoa(len(f.repairs)+1), Status: protocol.CheckUnchecked})
				return
			}
			for _, c := range facts.Checks {
				if c.Status == protocol.CheckPassed {
					name := "artifact:" + c.ID + ":" + c.Digest + ":" + c.Target
					f.artifacts = append(f.artifacts, protocol.ReceiptCheck{Name: name, Status: c.Status})
				}
			}
			for _, gap := range v.Gaps {
				f.checks = append(f.checks, protocol.ReceiptCheck{Name: gap.Code, Status: protocol.CheckUnchecked})
			}
		}
	case "file_write_finished":
		if ev.File != nil && ev.File.Outcome != "not_applied" {
			f.artifacts = nil
		}
		if ev.File != nil && ev.File.Outcome == "applied" {
			change(ev.File.Path)
			f.checks = nil
		}
	case "turn_undo", "work_combined":
		if u := ev.TurnUndo; u != nil && u.Commit != "" {
			for _, path := range u.Files {
				change(path)
			}
			f.checks = nil
			f.artifacts = nil
		}
	case "turn_range":
		if span := ev.TurnRange; span != nil && span.Attributed {
			for _, path := range span.Files {
				change(path)
			}
		}
	case "lsp_edit_finished":
		if edit := ev.LSPEditReceipt; edit != nil {
			for _, file := range edit.Files {
				if file.State == "applied" {
					change(file.Path)
					f.checks = nil
					f.artifacts = nil
				}
			}
		}
	case "file_write_unobserved":
		f.artifacts = nil
	case "tool_started":
		call := ev.ToolCall
		if call == nil {
			return
		}
		delete(f.commands, call.ID)
		var args struct{ Argv []string }
		if !call.Hosted && call.Name == "run_command" && json.Unmarshal(call.Arguments, &args) == nil {
			name := checkName(args.Argv)
			if name == "" {
				return
			}
			if f.commands == nil {
				f.commands = map[string]string{}
			}
			f.commands[call.ID] = name
		}
	case "command_finished":
		if ev.Command != nil {
			r := ev.Command.Receipt
			delete(f.commands, r.ToolCallID)
			if name := checkName(r.Argv); name != "" {
				f.command(name, r.ExitCode, r.Outcome == "exited" && r.OutputState == "complete" && r.DroppedBytes == 0)
			}
		}
	case "message":
		if m := ev.Message; m != nil && m.Role == provider.ToolRole {
			if name, ok := f.commands[m.ToolCallID]; ok {
				delete(f.commands, m.ToolCallID)
				var r struct {
					ExitCode     *int   `json:"exit_code"`
					Truncated    bool   `json:"truncated"`
					CaptureState string `json:"capture_state"`
				}
				confirmed := json.Unmarshal([]byte(m.Content), &r) == nil && !m.IsError && !r.Truncated &&
					(r.CaptureState == "" || r.CaptureState == "complete")
				f.command(name, r.ExitCode, confirmed)
			}
		}
	}
}

func checkName(argv []string) string {
	return strings.Join(slices.Sorted(maps.Keys(agent.CommandKinds(argv))), "+")
}

func (f *receiptEvidence) command(name string, code *int, confirmed bool) {
	status := protocol.CheckUnchecked
	if code != nil && *code != 0 {
		status = protocol.CheckFailed
	} else if code != nil && confirmed {
		status = protocol.CheckPassed
	}
	f.checks = append(f.checks, protocol.ReceiptCheck{Name: name, Status: status})
}
