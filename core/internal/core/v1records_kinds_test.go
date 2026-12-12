package core_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/vcs"
	"github.com/bivlabs/biv/core/protocol"
)

func v1RecordsKindEvents() []core.Event {
	graph := &core.GraphProgress{GraphID: "v1-graph"}
	return []core.Event{
		{Kind: "graph_submitted", Graph: &core.GraphView{ID: "v1-graph", ParentRunID: "v1-kinds", RootRunID: "v1-kinds"}},
		{Kind: "graph_cancel_requested", GraphProgress: graph},
		{Kind: "memory_gate", Gate: &core.GateRecall{}, GraphProgress: graph},
		{Kind: "acceptance_recorded", Acceptance: &core.AcceptanceRecord{}},
		{Kind: "action_classified", Action: &core.ActionRecord{}},
		{Kind: "approval_decided", ApprovalDecision: &core.ApprovalDecision{}},
		{Kind: "approval_requested", Approval: &core.ApprovalRequest{}},
		{Kind: "branch_kept", SavePoint: &core.SavePoint{}},
		{Kind: "brief", Purpose: "v1", Brief: &looprules.Brief{}, Todo: []looprules.Todo{{}}, Text: "v1"},
		{Kind: "brief_confirmed", Text: "v1"},
		{Kind: "brief_required"},
		{Kind: "browser_action", BrowserAction: &core.BrowserAction{}},
		{Kind: "browser_capability", BrowserCapability: &core.BrowserCapability{}},
		{Kind: "browser_read", BrowserRead: &core.BrowserRead{}},
		{Kind: "check_tree", CheckTree: &core.CheckTree{}},
		{Kind: "checklist_dispatch", ToolCall: &provider.ToolCall{}, Text: "v1"},
		{Kind: "command_output", CommandOutput: &core.CommandOutput{}},
		{Kind: "command_output_chunk", OutputChunk: &core.CommandOutputChunk{}},
		{Kind: "command_output_finalized", OutputManifest: &core.CommandOutputManifest{}},
		{Kind: "command_admission_failed", GraphAdmission: &core.GraphAdmissionFailure{}},
		{Kind: "command_finished", Command: &core.CommandEvidence{}},
		{Kind: "command_observation_rejected", ToolCall: &provider.ToolCall{}, Text: "v1"},
		{Kind: "command_started", Command: &core.CommandEvidence{}},
		{Kind: "command_targets_observed", Command: &core.CommandEvidence{}},
		{Kind: "compaction_started", Purpose: "v1", ModelRequest: &core.ModelRequest{}},
		{Kind: "computer_notice", Computer: &protocol.ComputerNotice{}},
		{Kind: "context_compacted", Checkpoint: &core.ContextCheckpoint{}},
		{Kind: "context_provider_state_dropped", Checkpoint: &core.ContextCheckpoint{}, StateDrop: &core.ProviderStateDrop{}},
		{Kind: "context_route_changed", RouteChange: &core.RouteChange{}},
		{Kind: "ext_notice", Extension: &protocol.ExtensionNotice{}, Text: "v1"},
		{Kind: "ext_offer_refreshed", Text: "v1"},
		{Kind: "ext_offer_snapshot", Text: "v1"},
		{Kind: "file_write_unobserved", File: &core.FileWriteEvidence{}},
		{Kind: "graph_admission_failed", GraphAdmission: &core.GraphAdmissionFailure{}},
		{Kind: "hook_stop_round", Message: &provider.Message{}},
		{Kind: "instruction_applied", Instruction: &core.Instruction{}, Message: &provider.Message{}, TaskMessage: &core.TaskMessage{}, Owner: &core.OwnerMark{}},
		{Kind: "instruction_queued", Purpose: "v1", Instruction: &core.Instruction{}, TaskMessage: &core.TaskMessage{}, Owner: &core.OwnerMark{}},
		{Kind: "instructions_withdrawn", Withdrawal: &core.InputWithdrawal{}},
		{Kind: "loop_growth_noticed"},
		{Kind: "lsp_edit_finished", LSPEditReceipt: &core.LSPEditReceipt{}},
		{Kind: "lsp_edit_reviewed", LSPEditReview: &core.LSPEditReview{}},
		{Kind: "lsp_edit_started", LSPEditReceipt: &core.LSPEditReceipt{}},
		{Kind: "lsp_projection", LanguageServers: []lsp.Server{{}}},
		{Kind: "memory_bundle", Bundle: &core.MemoryBundle{}},
		{Kind: "memory_compaction", Compaction: &core.MemoryCompaction{}},
		{Kind: "memory_learning_skipped", Text: "v1"},
		{Kind: "memory_projection", Memory: &core.MemoryProjection{}},
		{Kind: "model_info", ModelInfo: &provider.ModelInfo{}},
		{Kind: "model_recovery", Recovery: &core.RecoveryDecision{}},
		{Kind: "model_wait", ModelWait: &core.ModelWait{}},
		{Kind: "model_window", ModelWindow: &core.ModelWindow{}},
		{Kind: "pictures_held"},
		{Kind: "pictures_kept", PicturesKept: &protocol.PicturesKept{}},
		{Kind: "process_notice", Message: &provider.Message{}},
		{Kind: "process_started", Process: &processes.Record{}},
		{Kind: "proposal_recorded", Proposal: &core.ProposalReport{}},
		{Kind: "question_answered", Answer: &core.QuestionAnswer{}},
		{Kind: "question_assumed", Assumption: &decisions.Assumption{}},
		{Kind: "question_continuing"},
		{Kind: "question_recalled", Text: "v1", RecalledChoice: "v1"},
		{Kind: "question_requested", Question: &core.QuestionRequest{}, Extension: &protocol.ExtensionNotice{}, Computer: &protocol.ComputerNotice{}},
		{Kind: "read_reuse", ReadReuse: &core.ReadReuse{}},
		{Kind: "research_attempt", ToolCall: &provider.ToolCall{}},
		{Kind: "research_discovery", ResearchRead: &core.ResearchRead{}},
		{Kind: "research_lent", ReadsLent: 1},
		{Kind: "research_memory", Text: "v1"},
		{Kind: "research_notice", Text: "v1", ResearchSummary: &core.ResearchSummary{}},
		{Kind: "research_read", ResearchRead: &core.ResearchRead{}, ResearchSummary: &core.ResearchSummary{}},
		{Kind: "research_required", Message: &provider.Message{}},
		{Kind: "research_shared", ResearchRead: &core.ResearchRead{}, ResearchSummary: &core.ResearchSummary{}},
		{Kind: "research_waiver", ResearchWaiver: looprules.Waiver("v1"), Text: "v1"},
		{Kind: "review_created", Review: &core.ReviewRecord{}},
		{Kind: "save_point", SavePoint: &core.SavePoint{}},
		{Kind: "save_point_named", SavePoint: &core.SavePoint{}},
		{Kind: "session_label_changed", SessionLabel: &core.SessionLabelChange{}},
		{Kind: "skill_selection", SkillSelection: &core.SkillSelection{}},
		{Kind: "skills_projection", Skills: []skills.Document{{}}},
		{Kind: "source_read", SourceRead: &core.SourceRead{}},
		{Kind: "stop_requested"},
		{Kind: "stop_unconfirmed", Text: "v1"},
		{Kind: "task_admission_failed", GraphAdmission: &core.GraphAdmissionFailure{}},
		{Kind: "team_admission_failed", GraphAdmission: &core.GraphAdmissionFailure{}},
		{Kind: "team_created", Team: &core.TeamReceipt{}},
		{Kind: "thinking_delta", Text: "v1"},
		{Kind: "todo", Purpose: "v1", Todo: []looprules.Todo{{}}},
		{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{}},
		{Kind: "tool_results_folded", ToolFold: &core.ToolResultFold{}},
		{Kind: "trial_opened", Text: "v1"},
		{Kind: "trials_pruned", Trials: &core.TrialsSettled{}},
		{Kind: "trials_settled", Trials: &core.TrialsSettled{}},
		{Kind: "turn_continued", Text: "v1", Mutation: &core.MutationRecord{}},
		{Kind: "turn_range", TurnRange: &core.TurnRange{}},
		{Kind: "turn_undo", TurnUndo: &core.TurnUndo{}},
		{Kind: "work_combined", TurnUndo: &core.TurnUndo{}},
		{Kind: "working_copy", WorkingCopy: &vcs.WorkCopy{}},
		{Kind: "workspace_baseline", Workspace: &evidence.Observation{}, WorkspaceOrigin: &core.WorkspaceOrigin{}},
	}
}

func v1RecordsWriteKinds(t *testing.T, dir string) {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	run := core.Run{ID: "v1-kinds", SessionID: "v1-kinds", SessionIndex: 1, CreatedAt: at,
		Request: core.Request{RequestID: "v1-kinds", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
			Prompt: "v1 kinds", Mode: "work", Workspace: v1RecordsWorkspace, Loop: core.LoopRequest{Version: 1}}}
	if err := core.V1RecordsWriteJournalForTest(filepath.Join(dir, "runs", "v1-kinds.jsonl"), run, v1RecordsKindEvents()); err != nil {
		t.Fatal(err)
	}
}
