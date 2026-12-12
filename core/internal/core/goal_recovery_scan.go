package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/goals/recovery"
	"github.com/bivlabs/biv/core/internal/provider"
)

var errRecoveryScanLimit = errors.New("recovery inspection limit reached")

type recoveryToolCall struct {
	call     provider.ToolCall
	sequence uint64
	files    int
	closed   int
	denied   bool
}

type recoveryRunScan struct {
	run            Run
	calls          []*recoveryToolCall
	current        map[string]*recoveryToolCall
	starts         map[uint64]*recoveryFileEffect
	delegated      map[string]string
	denied         map[string]string
	state          State
	hosted         *ModelRequest
	hostedSequence uint64
	hostedResponse bool
}

type recoveryInspection struct {
	record  *goalRecoveryRecord
	runs    map[RunID]Run
	claimed map[RunID]bool
	files   map[string]goalRecoveryFile
	events  int
	bytes   int
}

func (inspection *recoveryInspection) limit(kind string, run RunID, sequence uint64, path string) {
	limit := GoalRecoveryLimit{Kind: kind, RunID: run, Sequence: sequence, Path: path}
	inspection.record.Review.AddLimit(limit)
}

func inspectRecoveryRuns(workspace string, runs map[RunID]*activeRun, quarantined func(RunID) bool, ctx context.Context, record *goalRecoveryRecord, ids []RunID) error {
	inspection := recoveryInspection{record: record, runs: map[RunID]Run{},
		claimed: map[RunID]bool{record.Review.UncertainRun: true}, files: map[string]goalRecoveryFile{}}
	ordered := []RunID{record.Review.UncertainRun}
	for _, id := range ids {
		if id != record.Review.UncertainRun {
			ordered = append(ordered, id)
		}
	}
	if len(ordered) > maxRecoveryRuns {
		inspection.limit("unavailable_lineage", "", 0, "")
		ordered = ordered[:maxRecoveryRuns]
	}
	for _, id := range ordered {
		active := runs[id]
		if active == nil || quarantined(id) {
			inspection.limit("unavailable_lineage", "", 0, "")
			continue
		}
		run, _ := active.journal.state()
		inspection.runs[id] = run
	}
	var receipt struct {
		Sequence uint64 `json:"sequence"`
	}
	if err := json.Unmarshal(record.Binding.Result.Receipt, &receipt); err != nil {
		return err
	}
	for _, id := range ordered {
		run, present := inspection.runs[id]
		if !present {
			continue
		}
		if run.State == Running || run.Request.Workspace != workspace ||
			run.Request.Intent == nil || *run.Request.Intent != record.Binding.Intent ||
			run.Request.Goal == nil || run.Request.Goal.ID != record.Review.GoalID ||
			run.Request.Goal.OperationID != record.Review.OperationID {
			inspection.limit("unavailable_lineage", id, 0, "")
		}
		scan := recoveryRunScan{run: run, current: map[string]*recoveryToolCall{},
			starts: map[uint64]*recoveryFileEffect{}, delegated: map[string]string{}, denied: map[string]string{}}
		hash := sha256.New()
		j := runs[id].journal
		j.mu.Lock()
		err := j.scanLocked(0, run.Sequence, func(event Event) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if inspection.events == maxRecoveryEvents {
				return errRecoveryScanLimit
			}
			inspection.events++
			raw, err := json.Marshal(event)
			if err != nil {
				return err
			}
			if inspection.bytes+len(raw) > maxRecoveryBytes {
				return errRecoveryScanLimit
			}
			inspection.bytes += len(raw)
			type knownEvent Event
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(new(knownEvent)); err != nil {
				inspection.limit("unsupported_effect", id, event.Sequence, "")
			}
			if _, err := hash.Write(append(raw, '\n')); err != nil {
				return err
			}
			if id == record.Review.UncertainRun && event.Sequence <= receipt.Sequence && event.Run != nil {
				scan.state = event.Run.State
			}
			inspection.visit(&scan, event)
			return nil
		})
		j.mu.Unlock()
		if err != nil && !errors.Is(err, errRecoveryScanLimit) {
			return err
		}
		proof := goalRecoveryRun{RunID: id, Through: run.Sequence, Complete: err == nil}
		if id == record.Review.UncertainRun && scan.state != Interrupted {
			proof.Complete = false
		}
		if proof.Complete {
			proof.SHA256 = fmt.Sprintf("%x", hash.Sum(nil))
		} else {
			inspection.limit("incomplete_journal", id, 0, "")
		}
		record.Binding.Runs = append(record.Binding.Runs, proof)
		inspection.finish(&scan)
	}
	for _, id := range ordered {
		if _, exists := inspection.runs[id]; exists && !inspection.claimed[id] {
			inspection.limit("unavailable_lineage", id, 0, "")
		}
	}
	paths := make([]string, 0, len(inspection.files))
	for path := range inspection.files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	if len(paths) > evidence.MaxScopePaths {
		inspection.limit("incomplete_observation", "", 0, "")
		paths = paths[:evidence.MaxScopePaths]
	}
	for _, path := range paths {
		record.Binding.Files = append(record.Binding.Files, inspection.files[path])
	}
	return nil
}

func (inspection *recoveryInspection) child(parent Run, child RunID, sequence uint64) {
	run, exists := inspection.runs[child]
	if !exists || run.ParentRunID != parent.ID || run.Depth != parent.Depth+1 ||
		taskRoot(run) != inspection.record.Review.UncertainRun {
		inspection.limit("unavailable_lineage", parent.ID, sequence, "")
		return
	}
	inspection.claimed[child] = true
}

func (inspection *recoveryInspection) visit(scan *recoveryRunScan, event Event) {
	limit := func(kind string) { inspection.limit(kind, scan.run.ID, event.Sequence, "") }
	if event.Redaction != nil {
		limit("incomplete_journal")
	}
	if event.Process != nil || event.BrowserAction != nil || event.LSPEditReceipt != nil {
		limit("external_outcome_unknown")
	}
	if event.Message != nil {
		for _, call := range event.Message.ToolCalls {
			if call.Hosted {
				limit("unsupported_effect")
			}
		}
	}
	switch event.Kind {
	case "model_request":
		if scan.hosted != nil {
			inspection.limit("external_outcome_unknown", scan.run.ID, scan.hostedSequence, "")
		}
		scan.hosted, scan.hostedSequence, scan.hostedResponse = nil, 0, false
		if event.ModelRequest != nil && (event.ModelRequest.WebSearch || event.ModelRequest.ImageGeneration) {
			scan.hosted, scan.hostedSequence = event.ModelRequest, event.Sequence
		}
	case "model_metrics":
		if scan.hosted != nil && event.ModelMetrics != nil && event.Purpose == "" &&
			event.ModelMetrics.Turn == scan.hosted.Turn && event.ModelMetrics.Attempt == scan.hosted.Attempt {
			scan.hostedResponse = event.ModelMetrics.Succeeded
		}
	case "message":
		if scan.hosted != nil && scan.hostedResponse && event.Message != nil && event.Message.Role == "assistant" {
			scan.hosted, scan.hostedSequence, scan.hostedResponse = nil, 0, false
		}
	case "tool_call_preview":
		if event.ToolPreview != nil && event.ToolPreview.Name == "image_generation" {
			limit("external_outcome_unknown")
		}
	case "tool_started":
		if event.ToolCall == nil || event.ToolCall.ID == "" {
			limit("incomplete_journal")
			return
		}
		call := &recoveryToolCall{call: *event.ToolCall, sequence: event.Sequence}
		scan.calls = append(scan.calls, call)
		scan.current[call.call.ID] = call
	case "file_write_started", "file_write_finished":
		inspection.file(scan, event)
	case "command_started", "command_finished", "command_output", "command_output_chunk", "command_output_finalized":
		limit("external_outcome_unknown")
		if event.Kind == "command_finished" && event.Command != nil && event.Command.Receipt.ExitCode != nil &&
			len(inspection.record.Review.Confirmed) < maxRecoveryFacts-evidence.MaxScopePaths {
			inspection.record.Review.Confirmed = append(inspection.record.Review.Confirmed, GoalRecoveryFact{
				Kind: "command_finished", RunID: scan.run.ID, Sequence: event.Sequence, ExitCode: event.Command.Receipt.ExitCode})
		}
	case "command_admission_failed":
		admission := event.GraphAdmission
		if admission == nil || admission.ExecutionStarted {
			limit("external_outcome_unknown")
			return
		}
		call := scan.current[admission.RequestID]
		if call != nil && call.call.Name == "run_command" {
			raw, err := json.Marshal(call.call)
			if err == nil && admission.RequestSHA256 == fmt.Sprintf("%x", sha256.Sum256(raw)) {
				call.denied = true
			}
		}
	case "task_spawned":
		if event.TaskResult == nil || event.TaskResult.Run.TaskRequest == nil {
			limit("unavailable_lineage")
			return
		}
		child := event.TaskResult.Run
		inspection.child(scan.run, child.ID, event.Sequence)
		raw, err := json.Marshal(child.TaskRequest)
		if err != nil {
			limit("unavailable_lineage")
			return
		}
		scan.delegated["task_spawn:"+child.TaskRequest.RequestID] = fmt.Sprintf("%x", sha256.Sum256(raw))
	case "team_created":
		if event.Team == nil || event.Team.ParentRunID != scan.run.ID || event.Team.State != "accepted" {
			limit("unavailable_lineage")
			return
		}
		for _, child := range event.Team.Members {
			inspection.child(scan.run, child.ID, event.Sequence)
		}
		raw, err := json.Marshal(event.Team.Request)
		if err != nil {
			limit("unavailable_lineage")
			return
		}
		scan.delegated["task_team:"+event.Team.Request.RequestID] = fmt.Sprintf("%x", sha256.Sum256(raw))
	case "graph_submitted":
		if event.Graph == nil || event.Graph.ParentRunID != scan.run.ID {
			limit("unavailable_lineage")
			return
		}
		for _, node := range event.Graph.Nodes {
			inspection.child(scan.run, node.RunID, event.Sequence)
		}
		raw, err := json.Marshal(event.Graph.Request)
		if err != nil {
			limit("unavailable_lineage")
			return
		}
		scan.delegated["task_graph:"+event.Graph.Request.RequestID] = fmt.Sprintf("%x", sha256.Sum256(raw))
	case "task_admission_failed", "team_admission_failed", "graph_admission_failed":
		if event.GraphAdmission == nil || event.GraphAdmission.ExecutionStarted {
			limit("unavailable_lineage")
			return
		}
		name := map[string]string{"task_admission_failed": "task_spawn", "team_admission_failed": "task_team",
			"graph_admission_failed": "task_graph"}[event.Kind]
		scan.denied[name+":"+event.GraphAdmission.RequestID] = event.GraphAdmission.RequestSHA256
	case "state", "context_prefix", "context_check", "model_recovery",
		"compaction_started", "usage", "context_compacted", "input_sources",
		"workspace_baseline", "text_delta", "thinking_delta", "model_wait", "model_info", "model_window",
		"memory_projection", "memory_bundle", "memory_gate", "memory_compaction", "memory_learning_skipped",
		"skills_projection", "lsp_projection", "skill_selection", "read_reuse",
		"approval_requested", "approval_decided", "question_requested", "question_answered",
		"instruction_queued", "instruction_applied", "instructions_withdrawn", "session_label_changed",
		"context_route_changed", "context_provider_state_dropped", "tool_results_folded", "review_created", "acceptance_recorded",
		"proposal_recorded", "completion_audit", "check_tree", "task_result", "graph_progress",
		"graph_cancel_requested", "process_notice", "action_classified":
	default:
		limit("unsupported_effect")
	}
}

func (inspection *recoveryInspection) finish(scan *recoveryRunScan) {
	if scan.hosted != nil {
		inspection.limit("external_outcome_unknown", scan.run.ID, scan.hostedSequence, "")
	}
	for sequence, start := range scan.starts {
		if !start.finished {
			inspection.limit("file_outcome_unknown", scan.run.ID, sequence, start.evidence.Path)
		}
	}
	for _, call := range scan.calls {
		kind := ""
		switch {
		case call.call.Hosted:
			kind = "unsupported_effect"
		case call.call.Name == "write_file" || call.call.Name == "edit_file" || call.call.Name == "append_file":
			if call.files != 1 || call.closed != 1 {
				kind = "file_outcome_unknown"
			}
		case call.call.Name == "read_file" || call.call.Name == "list_files" || call.call.Name == "find_files" || call.call.Name == "search" || call.call.Name == "route_map" ||
			call.call.Name == "read_input" || call.call.Name == "read_evidence_file" || call.call.Name == "read_evidence_manifest" ||
			call.call.Name == "task_list" || call.call.Name == "task_status" || call.call.Name == "task_wait" ||
			call.call.Name == "task_graph_status":
		case call.call.Name == "run_command":
			if !call.denied {
				kind = "external_outcome_unknown"
			}
		case call.call.Name == "task_spawn" || call.call.Name == "task_team" || call.call.Name == "task_graph":
			id, digest, err := recoveryTaskCall(call.call)
			key := call.call.Name + ":" + id
			if err != nil || digest == "" || scan.delegated[key] != digest && scan.denied[key] != digest {
				kind = "unavailable_lineage"
			}
		default:
			kind = "unsupported_effect"
		}
		if kind != "" {
			inspection.limit(kind, scan.run.ID, call.sequence, "")
		}
	}
}

func recoveryFileTool(call *recoveryToolCall) bool {
	return call != nil && !call.call.Hosted &&
		(call.call.Name == "write_file" || call.call.Name == "edit_file" || call.call.Name == "append_file")
}

type recoveryFileEffect struct {
	evidence FileWriteEvidence
	call     *recoveryToolCall
	finished bool
}

func (inspection *recoveryInspection) file(scan *recoveryRunScan, event Event) {
	fail := func(path string) { inspection.limit("file_outcome_unknown", scan.run.ID, event.Sequence, path) }
	file := event.File
	if file == nil || file.Path == "" || file.ToolCallID == "" {
		fail("")
		return
	}
	if _, err := evidence.Normalize(evidence.Scope{Paths: []string{file.Path}}); err != nil {
		fail(file.Path)
		return
	}
	if event.Kind == "file_write_started" {
		call := scan.current[file.ToolCallID]
		if !recoveryFileTool(call) || file.StartedSequence != 0 || file.Outcome != "" ||
			file.After != nil || file.Before != nil &&
			(file.Before.Path != file.Path || !recovery.SameFile(file.Before, *file.Before)) {
			fail(file.Path)
			return
		}
		call.files++
		scan.starts[event.Sequence] = &recoveryFileEffect{evidence: *file, call: call}
		return
	}
	start := scan.starts[file.StartedSequence]
	if start == nil || start.finished || file.StartedSequence >= event.Sequence ||
		file.Path != start.evidence.Path || file.ToolCallID != start.evidence.ToolCallID ||
		!recovery.SameEntries(file.Before, start.evidence.Before) {
		fail(file.Path)
		return
	}
	start.finished = true
	start.call.closed++
	fact := GoalRecoveryFact{RunID: scan.run.ID, Path: file.Path,
		StartedSequence: file.StartedSequence, FinishedSequence: event.Sequence}
	switch file.Outcome {
	case "applied":
		if file.After == nil || file.After.Path != file.Path || !recovery.SameFile(file.After, *file.After) {
			fail(file.Path)
			return
		}
		fact.Kind = "file_applied_and_matches"
	case "not_applied":
		if !recovery.SameEntries(file.Before, file.After) {
			fail(file.Path)
			return
		}
		fact.Kind = "file_not_applied_and_unchanged"
	default:
		fail(file.Path)
		return
	}
	if prior, exists := inspection.files[file.Path]; exists {
		if prior.Fact.RunID != scan.run.ID || prior.Fact.FinishedSequence >= file.StartedSequence ||
			!recovery.SameEntries(prior.After, file.Before) {
			fail(file.Path)
			return
		}
	}
	inspection.files[file.Path] = goalRecoveryFile{Fact: fact, After: file.After}
}

func recoveryTaskCall(call provider.ToolCall) (id, digest string, err error) {
	var raw []byte
	switch call.Name {
	case "task_spawn":
		var input TaskRequest
		if err = decodeRunTool(call.Arguments, &input); err != nil {
			return
		}
		if err = normalizeTaskWriteScope(&input); err != nil {
			return
		}
		id = input.RequestID
		raw, err = json.Marshal(input)
	case "task_team":
		var input TeamRequest
		if err = decodeRunTool(call.Arguments, &input); err != nil {
			return
		}
		for i := range input.Tasks {
			if err = normalizeTaskWriteScope(&input.Tasks[i]); err != nil {
				return
			}
		}
		id = input.RequestID
		raw, err = json.Marshal(input)
	case "task_graph":
		var input GraphRequest
		if err = decodeRunTool(call.Arguments, &input); err != nil {
			return
		}
		if err = validateGraph(input); err != nil {
			return
		}
		if err = normalizeGraphScopes(&input); err != nil {
			return
		}
		id = input.RequestID
		raw, err = json.Marshal(input)
	default:
		return "", "", ErrInvalid
	}
	if err == nil {
		digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	return
}
