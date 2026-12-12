package core

import (
	"encoding/json"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func (r *workResolution) inspect(run Run, events []Event, current bool) {
	fileRecord := goalRecoveryRecord{Review: GoalRecoveryReview{Unconfirmed: []GoalRecoveryLimit{}}}
	files := recoveryInspection{record: &fileRecord, files: map[string]goalRecoveryFile{}}
	scan := recoveryRunScan{run: run, current: map[string]*recoveryToolCall{}, starts: map[uint64]*recoveryFileEffect{}}
	results := map[string][]Event{}
	denied := map[uint64]bool{}
	fileEnds := map[string]Event{}
	fileStates := map[uint64]bool{}
	hostedDeclarations := []Event{}
	var hosted *ModelRequest
	var hostedStart Event
	hostedSucceeded := false
	for _, event := range events {
		if current && (event.Kind == "instruction_applied" && event.TaskMessage == nil ||
			event.Kind == "question_answered" && event.Answer != nil) {
			r.block("purpose_unconfirmed", event)
		}
		if event.Redaction != nil {
			r.block("evidence_incomplete", event)
		}
		switch event.Kind {
		case "model_request":
			if hosted != nil {
				r.block("external_effect_unresolved", hostedStart)
			}
			hosted, hostedSucceeded = nil, false
			if event.ModelRequest != nil && (event.ModelRequest.WebSearch || event.ModelRequest.ImageGeneration) {
				hosted, hostedStart = event.ModelRequest, event
			}
		case "model_metrics":
			if hosted != nil && event.ModelMetrics != nil && event.Purpose == "" &&
				event.ModelMetrics.Turn == hosted.Turn && event.ModelMetrics.Attempt == hosted.Attempt {
				hostedSucceeded = event.ModelMetrics.Succeeded
			}
		case "message":
			if event.Message != nil && event.Message.Role == provider.Assistant {
				declaresHosted := slices.ContainsFunc(event.Message.ToolCalls, func(call provider.ToolCall) bool { return call.Hosted })
				if declaresHosted {
					hostedDeclarations = append(hostedDeclarations, event)
				} else if hostedSucceeded {
					hosted = nil
				}
			}
			if event.Message != nil && event.Message.Role == provider.ToolRole {
				results[event.Message.ToolCallID] = append(results[event.Message.ToolCallID], event)
			}
		case "tool_started":
			if event.ToolCall == nil {
				r.block("evidence_incomplete", event)
				continue
			}
			call := &recoveryToolCall{call: *event.ToolCall, sequence: event.Sequence}
			scan.calls = append(scan.calls, call)
			scan.current[event.ToolCall.ID] = call
		case "file_write_started", "file_write_finished":
			r.fileEffect(run, event, &files, &scan, fileEnds, fileStates)
		case "file_write_unobserved":
			r.block("file_effect_unresolved", event)
		case "command_finished":
			if event.Command == nil || event.Command.Receipt.Outcome != tools.CommandOutcomeLaunchFailed &&
				(event.Command.Receipt.Outcome != tools.CommandOutcomeExited ||
					event.Command.Receipt.ExitCode == nil || *event.Command.Receipt.ExitCode != 0) {
				r.block("external_effect_unresolved", event)
			}
		case "command_admission_failed", "task_admission_failed", "team_admission_failed", "graph_admission_failed":
			if event.GraphAdmission != nil && !event.GraphAdmission.ExecutionStarted {
				admission := event.GraphAdmission
				var matched *recoveryToolCall
				for _, call := range scan.calls {
					if call.sequence >= event.Sequence {
						continue
					}
					if event.Kind == "command_admission_failed" && call.call.Name == "run_command" &&
						call.call.ID == admission.RequestID && digest(call.call) == admission.RequestSHA256 {
						if matched == nil || call.sequence > matched.sequence {
							matched = call
						}
					} else if id, hash, err := recoveryTaskCall(call.call); err == nil &&
						id == admission.RequestID && hash == admission.RequestSHA256 {
						if matched == nil || call.sequence > matched.sequence {
							matched = call
						}
					}
				}
				if matched != nil {
					denied[matched.sequence] = true
				}
			} else {
				r.block("evidence_incomplete", event)
			}
		case "command_observation_rejected":
			if event.ToolCall != nil && event.ToolCall.Name == "run_command" {
				call := scan.current[event.ToolCall.ID]
				if call != nil && call.sequence < event.Sequence && digest(call.call) == digest(*event.ToolCall) {
					denied[call.sequence] = true
				}
			}
		case "task_spawned":
			if event.TaskResult == nil {
				r.block("evidence_incomplete", event)
			} else {
				r.child(run.ID, event.TaskResult.Run.ID)
			}
		case "team_created":
			if event.Team == nil {
				r.block("evidence_incomplete", event)
			} else {
				for _, member := range event.Team.Members {
					r.child(run.ID, member.ID)
				}
			}
		case "graph_submitted":
			if event.Graph == nil {
				r.block("evidence_incomplete", event)
			} else {
				for _, node := range event.Graph.Nodes {
					r.child(run.ID, node.RunID)
				}
			}
		case "lsp_edit_started":
			closed := slices.ContainsFunc(events, func(later Event) bool {
				return later.Sequence > event.Sequence && event.LSPEditReceipt != nil && later.LSPEditReceipt != nil &&
					later.Kind == "lsp_edit_finished" && later.LSPEditReceipt.Input == event.LSPEditReceipt.Input &&
					later.LSPEditReceipt.State == "applied" && later.LSPEditReceipt.SynchronizationError == ""
			})
			if !closed {
				r.block("file_effect_unresolved", event)
			}
		case "lsp_edit_finished":
			if event.LSPEditReceipt == nil || event.LSPEditReceipt.State != "applied" && event.LSPEditReceipt.State != "denied" ||
				event.LSPEditReceipt.SynchronizationError != "" {
				r.block("file_effect_unresolved", event)
			}
		case "browser_action":
			r.browserCheck(event, events)
			if event.BrowserAction != nil && event.BrowserAction.Act != nil &&
				(event.BrowserAction.Error != "" || !event.BrowserAction.Act.Settled) {
				r.block("external_effect_unresolved", event)
			}
		case "process_started":
			if event.Process == nil || event.Process.ID == "" || event.Process.Owner.RunID != string(run.ID) {
				r.block("evidence_incomplete", event)
			} else {
				r.processes[event.Process.ID] = event
			}
		case "state", "context_prefix", "context_check", "model_recovery", "compaction_started", "usage",
			"context_compacted", "input_sources", "workspace_baseline", "text_delta", "thinking_delta",
			"model_wait", "model_info", "model_window", "memory_projection", "memory_bundle", "memory_gate", "memory_compaction",
			"memory_learning_skipped", "skills_projection", "lsp_projection", "skill_selection", "read_reuse",
			"tool_call_preview", "command_started", "command_output", "command_output_chunk", "command_output_finalized",
			"approval_requested", "approval_decided", "question_requested",
			"question_answered", "instruction_queued", "instruction_applied", "instructions_withdrawn",
			"session_label_changed", "context_route_changed", "context_provider_state_dropped", "tool_results_folded", "review_created",
			"acceptance_recorded", "proposal_recorded", "completion_audit", "check_tree", "task_result",
			"graph_progress", "graph_cancel_requested", "process_notice", "source_read",
			"browser_read", "browser_capability", "shell_result", "lsp_edit_reviewed", "action_classified":
		default:
			r.block("evidence_incomplete", event)
		}
	}
	if hosted != nil {
		r.block("external_effect_unresolved", hostedStart)
	}
	for _, declaration := range hostedDeclarations {
		if !hostedWorkSettled(events, declaration) {
			r.block("external_effect_unresolved", declaration)
		}
	}
	for _, limit := range fileRecord.Review.Unconfirmed {
		if limit.Sequence != 0 && limit.Sequence <= uint64(len(events)) {
			r.block("file_effect_unresolved", events[limit.Sequence-1])
		} else {
			r.block("file_effect_unresolved")
		}
	}
	for sequence, started := range scan.starts {
		if !started.finished {
			r.block("file_effect_unresolved", events[sequence-1])
		}
	}
	for _, call := range scan.calls {
		var reply *Event
		for i, event := range results[call.call.ID] {
			if event.Sequence > call.sequence {
				reply = &results[call.call.ID][i]
				break
			}
		}
		start := events[call.sequence-1]
		if recoveryFileTool(call) {
			if call.files != 1 || call.closed != 1 {
				r.block("file_effect_unresolved", start)
			}
			continue
		}
		if call.call.Name == "run_command" {
			var outcome struct {
				ExitCode    *int            `json:"exit_code"`
				LaunchError json.RawMessage `json:"launch_error"`
			}
			if denied[call.sequence] {
				continue
			}
			if reply == nil || json.Unmarshal([]byte(reply.Message.Content), &outcome) != nil ||
				(len(outcome.LaunchError) == 0 || string(outcome.LaunchError) == "null") &&
					(outcome.ExitCode == nil || *outcome.ExitCode != 0 || reply.Message.IsError) {
				r.block("external_effect_unresolved", start)
			}
		} else if call.call.Hosted && (reply == nil || reply.Message.IsError) {
			r.block("external_effect_unresolved", start)
		} else if !call.call.Hosted && !knownWorkTool(call.call.Name) {
			r.block("evidence_incomplete", start)
		} else if reply != nil && reply.Message.IsError &&
			slices.Contains([]string{"browser_act", "process_start", "process_input", "memory_update"}, call.call.Name) {
			r.block("external_effect_unresolved", start)
		} else if reply == nil && !denied[call.sequence] {
			r.block("evidence_incomplete", start)
		}
	}
}

func knownWorkTool(name string) bool {
	switch name {
	case "read_file", "list_files", "find_files", "search", "route_map", "read_input", "ask_user",
		"read_evidence_file", "read_evidence_manifest", "read_command_output", "read_run_event",
		"read_source", "read_page", "search_web", "observe_html", "browser_open", "browser_snapshot",
		"browser_find", "browser_text", "browser_screenshot", "browser_wait", "browser_act", "browser_console",
		"browser_baseline", "browser_layout", "browser_contrast", "browser_motion", "browser_style", "lsp_query",
		"skill_read", "skill_select", "memory_search", "memory_get", "memory_update", "memory_source",
		"conversation_search", "conversation_read", "task_spawn", "task_team", "task_graph",
		"task_list", "task_status", "task_wait", "task_send", "task_cancel", "task_graph_status", "task_graph_cancel",
		"process_start", "process_input", "process_cancel", "process_status", "process_wait", "process_list":
		return true
	default:
		return false
	}
}
